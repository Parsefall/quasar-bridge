package playerlink

import (
	"bufio"
	"encoding/json/v2"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOrionRelay(t *testing.T) {
	for _, s := range []string{"", "https://example.com", "file:bad", "a\nb", "  "} {
		if valid(s) {
			t.Fatal(s)
		}
	}
	if !valid("Группа крови") {
		t.Fatal("valid search refused")
	}
	for _, status := range []string{"opened", "failed", "forged"} {
		a, b := net.Pipe()
		input := make(chan string, 1)
		input <- status
		r, w := io.Pipe()
		done := make(chan error, 1)
		go func() { done <- serve(a, input, w); a.Close(); w.Close() }()
		_, _ = io.WriteString(b, "{\"query\":\"Группа крови\"}\n")
		line, err := bufio.NewReader(r).ReadBytes('\n')
		var req Request
		if err != nil || json.Unmarshal(line, &req) != nil || req.Query != "Группа крови" {
			t.Fatal(err)
		}
		got, err := bufio.NewReader(b).ReadString('\n')
		b.Close()
		_, _ = io.ReadAll(r)
		if err != nil || (<-done) != nil || (got == "opened\n") != (status == "opened") {
			t.Fatal(err, string(got))
		}
		b.Close()
		r.Close()
	}
}

func TestOrionControlDuringStream(t *testing.T) {
	// Both Windows and Linux restrict Unix socket path lengths.
	path := filepath.Join(t.TempDir(), "seek")
	if len(path) > 99 {
		t.Skip("test socket path too long")
	}
	a, b := net.Pipe()
	defer b.Close()
	in := make(chan string, 5)
	r, w := io.Pipe()
	defer r.Close()
	done := make(chan error, 1)
	go func() { defer a.Close(); defer w.Close(); done <- stream(a, in, w, path) }()
	_ = b.SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = io.WriteString(b, "S")
	lines := bufio.NewReader(r)
	if msg, e := lines.ReadString('\n'); e != nil || msg != "{\"capture\":true}\n" {
		t.Fatal(e, msg)
	}
	deadline := time.Now().Add(time.Second)
	for {
		c, e := net.DialTimeout("unix", path, 100*time.Millisecond)
		if e == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(e)
		}
		time.Sleep(10 * time.Millisecond)
	}
	reply := make(chan string, 1)
	go func() { reply <- requestSeek(t.Context(), path, "перемотай на 1:38") }()
	line, e := lines.ReadBytes('\n')
	var cmd control
	if e != nil || json.Unmarshal(line, &cmd) != nil || cmd.Seek != "перемотай на 1:38" {
		t.Fatal(e, string(line))
	}
	in <- "result {\"id\":\"stale\",\"status\":\"invalid\"}"
	in <- "result {\"id\":\"" + cmd.ID + "\",\"status\":\"moved\"}"
	if got := <-reply; got != "moved" {
		t.Fatal(got)
	}
	in <- "audio TUwz"
	out := make([]byte, 3)
	if _, e := io.ReadFull(b, out); e != nil || string(out) != "ML3" {
		t.Fatal(e, string(out))
	}
	in <- "end"
	if line, e := lines.ReadString('\n'); e != nil || line != "{\"stop\":true}\n" {
		t.Fatal(e, line)
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}

func TestOrionResumeProtocol(t *testing.T) {
	id := "A9b_12-c3De"
	for _, r := range []Request{
		{Query: "search", Video: id, Position: new(1.0)},
		{Video: "https://bad", Position: new(1.0)},
		{Video: id, Position: new(-0.2)},
		{Video: id, Position: new(604800.0)},
		{Video: id},
		{Query: "search", Position: new(3.0)},
	} {
		if r.valid() {
			t.Fatal("invalid resume accepted", r)
		}
	}
	for _, pos := range []float64{0, 31.25, 20000} {
		req := Request{Video: id, Position: &pos}
		raw, err := json.Marshal(req)
		var r Request
		if err != nil || json.Unmarshal(raw, &r) != nil || !r.valid() || r.Query != "" || *r.Position != pos || r.Video != id {
			t.Fatal("bookmark lost", string(raw), err)
		}
	}
	s := State{Status: "playing", Video: id, Position: 20, Duration: 20}
	if s.CanResume() {
		t.Fatal("cannot resume past end")
	}
	s.Position = 10
	if !s.CanResume() {
		t.Fatal("valid bookmark rejected")
	}
	s.Status = "offline"
	if s.CanResume() {
		t.Fatal("stale bookmark")
	}
}

func TestOrionCloseVideoDoesNotStartStream(t *testing.T) {
	if (Request{CloseVideo: "12345678901", Query: "unexpected"}).valid() || (Request{CloseVideo: "bad"}).valid() {
		t.Fatal("invalid close")
	}
	a, b := net.Pipe()
	defer b.Close()
	_ = b.SetDeadline(time.Now().Add(2 * time.Second))
	input := make(chan string, 1)
	input <- "closed"
	var out strings.Builder
	done := make(chan error, 1)
	go func() { defer a.Close(); done <- serve(a, input, &out) }()
	line := "{\"close_video\":\"12345678901\"}\n"
	if _, err := io.WriteString(b, line); err != nil {
		t.Fatal(err)
	}
	ack, err := bufio.NewReader(b).ReadString('\n')
	if err != nil || ack != "closed\n" || <-done != nil || out.String() != line {
		t.Fatal(ack, err)
	}
}

func TestOrionVKProtocol(t *testing.T) {
	id := "123456789ab"
	for _, r := range []Request{
		{VK: "song", Query: "yt"},
		{VK: "song", CloseVideo: id},
		{VK: "song", Video: id},
		{VK: "song", Position: new(1.0)},
		{VK: "https://bad"},
		{VK: "a\nb"},
		{VK: "song", Video: id, Position: new(-1.0)},
	} {
		if r.valid() {
			t.Fatal("invalid VK request accepted", r)
		}
	}
	for _, r := range []Request{{VK: "Кино"}, {VK: "Кино", Video: id, Position: new(10.0)}} {
		raw, err := json.Marshal(r)
		var decoded Request
		if err != nil || json.Unmarshal(raw, &decoded) != nil || !decoded.valid() || decoded.VK != r.VK || decoded.Video != r.Video || decoded.Query != "" {
			t.Fatal("lost VK source", r)
		}
	}
}

func TestOrionModes(t *testing.T) {
	for _, r := range []Request{{Mode: "album", Query: "yt"}, {VK: "library", Mode: "other"}, {VK: "library", Index: 2}, {VK: "library", Mode: "library", Index: -1, Video: "123456789ab", Position: new(3.0)}} {
		if r.valid() {
			t.Fatal(r)
		}
	}
	for _, mode := range []string{"track", "search", "album", "library", "library_album"} {
		s := State{Status: "playing", VK: "music", Mode: mode, Index: 21, Video: "123456789ab", Position: 12, Duration: 31}
		if !s.CanResume() {
			t.Fatal(s)
		}
	}
}
