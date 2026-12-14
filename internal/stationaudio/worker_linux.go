package stationaudio

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const runtimeDir = "/data/orion-audio-v1"

func worker(ctx context.Context, args ...string) *exec.Cmd {
	dir := runtimeDir + "/py"
	cmd := exec.CommandContext(ctx, dir+"/ld", append([]string{"--library-path", dir + "/lib"}, args...)...)
	cmd.Env = []string{"HOME=/nonexistent", "LANG=C.UTF-8", "PYTHONUTF8=1", "PYTHONHOME=" + dir, "PYTHONPATH=" + dir + "/modules", "PYTHONPYCACHEPREFIX=" + runtimeDir + "/cache", "SSL_CERT_FILE=/system/vendor/quasar/ca-certificates.crt", "OPENBLAS_NUM_THREADS=1", "OMP_NUM_THREADS=1"}
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if os.Geteuid() == 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: 65534, Gid: 65534, Groups: []uint32{}}
	}
	cmd.WaitDelay = time.Second
	return cmd
}

func workerJSON(ctx context.Context, arg, result any) error {
	data, e := json.Marshal(arg)
	if e != nil || len(data) > 150000 {
		return errVideo
	}
	cmd := worker(ctx, runtimeDir+"/py/python", "-s", "-B", "public_audio.py")
	cmd.Env = append(cmd.Env, "TMPDIR="+runtimeDir+"/py/js/temp")
	cmd.Stdin = bytes.NewReader(data)
	pipe, e := cmd.StdoutPipe()
	if e != nil || cmd.Start() != nil {
		return errVideo
	}
	b, e := io.ReadAll(io.LimitReader(pipe, 160001))
	pipe.Close()
	if cmd.Wait() != nil || e != nil || len(b) > 160000 || json.Unmarshal(b, result) != nil {
		return errVideo
	}
	return nil
}

// The signed source never appears in FFmpeg arguments or diagnostic output.
// Only the local decoder can request byte ranges via this per-play path.
type audioProxy struct {
	path string
	v    *video
	size int64
}

func (p audioProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != p.path || (r.Method != "GET" && r.Method != "HEAD") {
		http.NotFound(w, r)
		return
	}
	lo, hi := int64(0), p.size-1
	raw := r.Header.Get("Range")
	if raw != "" {
		left, right, ok := strings.Cut(strings.TrimPrefix(raw, "bytes="), "-")
		var e error
		if !ok || !strings.HasPrefix(raw, "bytes=") {
			w.WriteHeader(416)
			return
		}
		lo, e = strconv.ParseInt(left, 10, 64)
		if e == nil && right != "" {
			hi, e = strconv.ParseInt(right, 10, 64)
		}
		if e != nil || lo < 0 || lo >= p.size || hi < lo {
			w.WriteHeader(416)
			return
		}
		hi = min(hi, p.size-1)
	}
	h := w.Header()
	h.Set("Accept-Ranges", "bytes")
	h.Set("Content-Type", "audio/webm")
	if p.v.Kind == "m4a" {
		h.Set("Content-Type", "audio/mp4")
	}
	h.Set("Content-Length", strconv.FormatInt(hi-lo+1, 10))
	if raw != "" {
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", lo, hi, p.size))
		w.WriteHeader(206)
	}
	if r.Method == "HEAD" {
		return
	}
	for lo <= hi {
		end := min(lo+1024*1024-1, hi)
		res, e := p.v.request(r.Context(), lo, end)
		if e != nil {
			return
		}
		n, e := io.CopyN(w, res.Body, end-lo+1)
		res.Body.Close()
		if e != nil || n == 0 {
			return
		}
		lo += n
	}
}

type converter struct {
	io.ReadCloser
	server *http.Server
	cmd    *exec.Cmd
	cancel context.CancelFunc
}

func (c *converter) Close() error {
	c.cancel()
	c.server.Close()
	c.ReadCloser.Close()
	return c.cmd.Wait()
}

func convertVideo(ctx context.Context, v *video, at float64) (io.ReadCloser, error) {
	if v.size <= 0 || v.size > 2<<30 {
		return nil, errVideo
	}
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, errVideo
	}
	path := "/" + rand.Text() + "." + v.Kind
	origin := "http://" + l.Addr().String() + path
	srv := &http.Server{Handler: audioProxy{path, v, v.size}, ReadHeaderTimeout: 2 * time.Second, MaxHeaderBytes: 8192, IdleTimeout: 3 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go srv.Serve(l)
	job, cancel := context.WithCancel(ctx)
	args := []string{runtimeDir + "/ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-nostats", "-threads", "1", "-filter_threads", "1", "-protocol_whitelist", "http,tcp", "-probesize", "65536", "-analyzeduration", "200000", "-ss", fmt.Sprintf("%.3f", at)}
	if v.Kind == "webm" {
		args = append(args, "-f", "matroska")
	} else {
		args = append(args, "-f", "mov")
	}
	args = append(args, "-i", origin, "-map", "0:a:0", "-vn", "-sn", "-dn", "-map_metadata", "-1", "-ar", "44100", "-ac", "2", "-c:a", "libmp3lame", "-b:a", "192k", "-id3v2_version", "0", "-write_xing", "0", "-flush_packets", "1", "-f", "mp3", "pipe:1")
	cmd := worker(job, args...)
	pipe, e := cmd.StdoutPipe()
	if e != nil || cmd.Start() != nil {
		cancel()
		srv.Close()
		return nil, errVideo
	}
	return &converter{pipe, srv, cmd, cancel}, nil
}
