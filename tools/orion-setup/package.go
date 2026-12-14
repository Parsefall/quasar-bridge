package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/ulikunitz/xz"
)

//go:embed packages.json
var manifest []byte

//go:embed speaker.pack
var speaker []byte

type part struct {
	Name, Path, SHA256 string
	Size               int64
}
type bundle struct {
	w     *tar.Writer
	added map[string]bool
}

func (b bundle) add(name string, data []byte, executable bool) error {
	if b.added[name] {
		return nil
	}
	if !validPath(name) {
		return errors.New("unsafe path")
	}
	mode := int64(0644)
	if executable {
		mode = 0755
	}
	if err := b.w.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	b.added[name] = true
	_, err := b.w.Write(data)
	return err
}
func validPath(name string) bool {
	return name != "" && !strings.ContainsAny(name, "\\:\x00") && path.Clean(name) == name && !strings.HasPrefix(name, "/") && !strings.HasPrefix(name, "..")
}

func debData(raw []byte) ([]byte, error) {
	if !bytes.HasPrefix(raw, []byte("!<arch>\n")) {
		return nil, errors.New("invalid Debian archive")
	}
	for buf := raw[8:]; len(buf) >= 60; {
		header := buf[:60]
		buf = buf[60:]
		n, e := strconv.Atoi(strings.TrimSpace(string(header[48:58])))
		if e != nil || n <= 0 || n > len(buf) {
			break
		}
		if strings.TrimSuffix(strings.TrimSpace(string(header[:16])), "/") == "data.tar.xz" {
			return buf[:n], nil
		}
		n += n % 2
		if n > len(buf) {
			break
		}
		buf = buf[n:]
	}
	return nil, errors.New("data.tar.xz not found")
}
func (b bundle) unpackDeb(data []byte) error {
	payload, e := debData(data)
	if e != nil {
		return e
	}
	stream, e := xz.NewReader(bytes.NewReader(payload))
	if e != nil {
		return e
	}
	rd := tar.NewReader(stream)
	files := map[string][]byte{}
	aliases := map[string]string{}
	for {
		h, err := rd.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(h.Name, "./")
		dst := ""
		switch {
		case name == "usr/bin/python3.13":
			dst = "python"
		case name == "usr/bin/qjs":
			dst = "js/qjs.bin"
		case strings.HasPrefix(name, "usr/lib/python3.13/"):
			dst = name[4:]
		case strings.HasPrefix(name, "usr/lib/aarch64-linux-gnu/") || strings.HasPrefix(name, "lib/aarch64-linux-gnu/"):
			if !strings.Contains(path.Base(name), ".so") {
				continue
			}
			dst = "lib/" + path.Base(name)
		default:
			continue
		}
		if h.Typeflag == tar.TypeSymlink || h.Typeflag == tar.TypeLink {
			aliases[dst] = path.Join(path.Dir(dst), path.Base(h.Linkname))
			continue
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		v, err := io.ReadAll(rd)
		if err != nil {
			return err
		}
		files[dst] = v
	}
	for dst, orig := range aliases {
		for i := 0; i < 5; i++ {
			if files[orig] != nil {
				files[dst] = files[orig]
				break
			}
			orig = aliases[orig]
		}
	}
	for name, bin := range files {
		if name == "lib/ld-linux-aarch64.so.1" {
			if e := b.add("audio/py/ld", bin, true); e != nil {
				return e
			}
		}
		if e := b.add("audio/py/"+name, bin, bytes.HasPrefix(bin, []byte("\x7fELF"))); e != nil {
			return e
		}
	}
	return nil
}
func (b bundle) wheel(raw []byte) error {
	z, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if e != nil {
		return e
	}
	for _, f := range z.File {
		name := f.Name
		dst := ""
		switch {
		case strings.HasPrefix(name, "imageio_ffmpeg/binaries/ffmpeg-"):
			dst = "audio/ffmpeg"
		case strings.HasPrefix(name, "yt_dlp/") && strings.HasSuffix(name, ".py"):
			dst = "audio/py/modules/" + name
		case strings.HasPrefix(name, "yt_dlp_ejs/") && (strings.HasSuffix(name, ".py") || strings.HasSuffix(name, ".js")):
			dst = "audio/py/js/" + name
		default:
			continue
		}
		r, e := f.Open()
		if e != nil {
			return e
		}
		body, e := io.ReadAll(r)
		r.Close()
		if e != nil {
			return e
		}
		if e = b.add(dst, body, dst == "audio/ffmpeg"); e != nil {
			return e
		}
	}
	return nil
}

func fetchPart(p part) ([]byte, error) {
	client := &http.Client{Timeout: 120 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	urls := []string{p.Path}
	if strings.HasPrefix(p.Path, "pool/") {
		urls = []string{"https://deb.debian.org/debian/" + p.Path, "https://ftp.debian.org/debian/" + p.Path, "https://snapshot.debian.org/archive/debian/20261214T000000Z/" + p.Path}
	}
	for _, u := range urls {
		resp, e := client.Get(u)
		if e != nil {
			continue
		}
		data, e := io.ReadAll(io.LimitReader(resp.Body, p.Size+1))
		resp.Body.Close()
		if resp.StatusCode == 200 && e == nil && validPart(p, data) {
			return data, nil
		}
	}
	return nil, fmt.Errorf("не удалось получить проверенный пакет %s", p.Name)
}
func validPart(p part, raw []byte) bool {
	return int64(len(raw)) == p.Size && fmt.Sprintf("%x", sha256.Sum256(raw)) == p.SHA256
}

func assemble(out io.Writer, get func(part) ([]byte, error)) error {
	gz, _ := gzip.NewWriterLevel(out, gzip.BestSpeed)
	b := bundle{tar.NewWriter(gz), map[string]bool{}}
	src, e := gzip.NewReader(bytes.NewReader(speaker))
	if e != nil {
		return e
	}
	rd := tar.NewReader(src)
	for {
		h, e := rd.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		data, e := io.ReadAll(rd)
		if e != nil {
			return e
		}
		if e = b.add(h.Name, data, h.Mode&0111 != 0); e != nil {
			return e
		}
	}
	var parts []part
	if e = json.Unmarshal(manifest, &parts); e != nil {
		return e
	}
	for i, p := range parts {
		fmt.Printf("  %2d/%d   %s\n", i+1, len(parts), p.Name)
		data, e := get(p)
		if e != nil {
			return e
		}
		if !validPart(p, data) {
			return fmt.Errorf("SHA-256: %s", p.Name)
		}
		if strings.HasPrefix(p.Path, "pool/") {
			e = b.unpackDeb(data)
		} else {
			e = b.wheel(data)
		}
		if e != nil {
			return fmt.Errorf("%s: %w", p.Name, e)
		}
	}
	for _, p := range []string{"bridge/bin/quasar-bridge", "audio/ffmpeg", "audio/py/python", "audio/py/ld", "audio/py/lib/libssl.so.3", "audio/py/js/qjs", "audio/py/js/qjs.bin", "audio/py/js/yt_dlp_ejs/yt/solver/lib.min.js", "audio/py/modules/yt_dlp/__init__.py", "install-orion.sh"} {
		if !b.added[p] {
			return fmt.Errorf("missing %s", p)
		}
	}
	if e = b.w.Close(); e != nil {
		return e
	}
	return gz.Close()
}
