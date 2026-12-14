package stationaudio

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hajimehoshi/go-mp3"
)

// Only the owner's SSH command can change playback credentials. There is
// no network listener, HTTP API, model tool, profile reader or export.
const sessionPath = "/data/opt/quasar-bridge/youtube-player/session.txt"
const maxSession = 64 << 10

func youtubeFile(data []byte) bool {
	if len(data) == 0 || len(data) > maxSession || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if !strings.HasPrefix(lines[0], "# Netscape HTTP Cookie File") && !strings.HasPrefix(lines[0], "# HTTP Cookie File") {
		return false
	}
	count := 0
	for _, line := range lines {
		if line == "" || strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "#HttpOnly_") {
			continue
		}
		fields := strings.Split(strings.TrimPrefix(line, "#HttpOnly_"), "\t")
		if len(fields) != 7 || strings.ContainsAny(line, "\r\n") || len(fields[5]) == 0 || !strings.HasPrefix(fields[2], "/") {
			return false
		}
		host := strings.TrimPrefix(strings.ToLower(fields[0]), ".")
		if host != "youtube.com" && host != "www.youtube.com" && host != "music.youtube.com" && host != "m.youtube.com" {
			return false
		}
		if (fields[1] != "TRUE" && fields[1] != "FALSE") || (fields[3] != "TRUE" && fields[3] != "FALSE") {
			return false
		}
		if fields[4] != "" {
			if _, err := strconv.ParseUint(fields[4], 10, 63); err != nil {
				return false
			}
		}
		count++
	}
	return count > 0
}
func readSession(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > maxSession {
		return nil, ErrConfirmation
	}
	b, err := os.ReadFile(path)
	if err != nil || !youtubeFile(b) {
		clear(b)
		return nil, ErrConfirmation
	}
	return b, nil
}
func storeSession(path string, b []byte) error {
	if !youtubeFile(b) {
		return ErrConfirmation
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	d, err := os.Lstat(dir)
	if err != nil || !d.IsDir() || d.Mode().Perm()&0077 != 0 {
		return ErrConfirmation
	}
	tmp, err := os.CreateTemp(dir, ".pair-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(b); err == nil {
		err = tmp.Sync()
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Probe the same resolver, range request, converter and MP3 decoder as
// playback. Never register a playback ticket or open a sound device.
func verifySession(ctx context.Context, data []byte) string {
	c, cancel := context.WithTimeout(ctx, 42*time.Second)
	defer cancel()
	v, err := resolveWithSession(c, "", "aqz-KE-bpKQ", data)
	if errors.Is(err, ErrConfirmation) {
		return "login"
	}
	if err != nil {
		return "source"
	}
	src, err := convertVideo(c, v, v.after(0))
	if err != nil {
		return "decoder"
	}
	defer src.Close()
	dec, err := mp3.NewDecoder(src)
	if err != nil {
		return "decoder"
	}
	buf := make([]byte, 8192)
	offset := 0
	for offset < dec.SampleRate()*4*5 {
		n, e := dec.Read(buf)
		for i := 1; i < n; i += 2 {
			if buf[i] > 1 && buf[i] < 254 {
				return "ok"
			}
		}
		offset += n
		if e != nil || n == 0 {
			break
		}
	}
	return "decoder"
}

func SetupYouTube(in io.Reader, out io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	done := make(chan struct{})
	go func() { serveSetup(ctx, in, out, sessionPath, verifySession); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}
func serveSetup(ctx context.Context, in io.Reader, out io.Writer, path string, verify func(context.Context, []byte) string) {
	reader := bufio.NewReader(in)
	send := func(s string) { fmt.Fprintln(out, s) }
	send("orion-youtube-1")
	for ctx.Err() == nil {
		op, err := reader.ReadSlice('\n')
		if err != nil || len(op) > 32 {
			return
		}
		cmd := strings.TrimSpace(string(op))
		switch {
		case cmd == "quit":
			return
		case cmd == "status" || cmd == "test":
			b, err := readSession(path)
			if err != nil {
				send("invalid")
			} else if len(b) == 0 {
				send("empty")
			} else if cmd == "status" {
				send("paired")
			} else {
				send(verify(ctx, b))
			}
			clear(b)
		case cmd == "remove":
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				send("storage")
			} else {
				send("empty")
			}
		case strings.HasPrefix(cmd, "pair "):
			n, e := strconv.Atoi(strings.TrimPrefix(cmd, "pair "))
			if e != nil || n < 1 || n > maxSession {
				send("invalid")
				return
			}
			b := make([]byte, n)
			if _, e = io.ReadFull(reader, b); e != nil {
				clear(b)
				return
			}
			result := "invalid"
			if youtubeFile(b) {
				result = verify(ctx, b)
				if result == "ok" && (ctx.Err() != nil || storeSession(path, b) != nil) {
					result = "storage"
				}
			}
			clear(b)
			send(result)
		default:
			send("invalid")
			return
		}
	}
}
