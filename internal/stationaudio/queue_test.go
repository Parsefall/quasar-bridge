package stationaudio

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestOrionCatalog(t *testing.T) {
	raw := `{"data":[{"id":"abc","is_streamable":true,"title":"First","user":{"name":"A"},"duration":11},{"id":"abc","title":"dup","is_streamable":true,"duration":12},{"id":"xyz","title":"private","is_streamable":true,"is_stream_gated":true,"duration":10},{"id":"../x","title":"bad","is_streamable":true,"duration":10},{"id":"p","title":"unlisted","is_unlisted":true,"is_streamable":true,"duration":10},{"id":"def","title":"second","is_streamable":true,"duration":12}]}`
	q, e := parseTracks(strings.NewReader(raw))
	if e != nil {
		t.Fatal(e)
	}
	tr, _ := q.Current()
	if tr.Title != "First" || tr.Artist != "A" || len(q.list) != 2 {
		t.Fatal(tr, len(q.list))
	}
	if !q.Command("next") || q.Command("next") || !q.Command("previous") || q.Command("previous") {
		t.Fatal("order")
	}
	for _, op := range []string{"repeat", "shuffle", "normal", "ordered", "restart"} {
		if !q.Command(op) {
			t.Fatal(op)
		}
	}
	for _, u := range []string{"https://127.0.0.1/", "http://api.audius.co/", "https://api.audius.co:444/", "https://audius.co.example.com/", "https://evil@foo.audius.co/"} {
		req, _ := http.NewRequest("GET", u, nil)
		if client.CheckRedirect(req, nil) == nil {
			t.Fatal("bad redirect")
		}
	}
}
func packet(v byte) []byte {
	f := make([]byte, 417)
	copy(f, []byte{0xff, 0xfb, 0x90, 0x00, v})
	return f
}
func TestOrionQueue(t *testing.T) {
	head := []byte("ID3\x03\x00\x00\x00\x00\x00\x01x")
	q := newQueue([]Track{{ID: "a"}, {ID: "b"}}, func(c context.Context, tr Track, at int64) (io.ReadCloser, error) {
		data := append(head, bytes.Repeat(packet(tr.ID[0]), 3)...)
		return io.NopCloser(bytes.NewReader(data[at:])), nil
	})
	var b bytes.Buffer
	e := q.Stream(t.Context(), func(r io.Reader) error { _, e := io.Copy(&b, r); return e })
	if e != nil || !bytes.Equal(b.Bytes(), append(bytes.Repeat(packet('a'), 3), bytes.Repeat(packet('b'), 3)...)) {
		t.Fatal(e, b.Len())
	}
	if n, _ := frame([]byte{0xff, 0xfd, 0x90, 0x00}); n != 0 {
		t.Fatal("layer II")
	}
	if n, _ := frame([]byte{0xff, 0xf3, 0x80, 0x00}); n != 208 {
		t.Fatal(n)
	}
}
func TestOrionInterrupt(t *testing.T) {
	started := make(chan struct{})
	q := newQueue([]Track{{ID: "x"}, {ID: "y"}}, func(c context.Context, tr Track, at int64) (io.ReadCloser, error) {
		if tr.ID == "x" {
			close(started)
			<-c.Done()
			return nil, c.Err()
		}
		return io.NopCloser(bytes.NewReader(bytes.Repeat(packet('b'), 88)[at:])), nil
	})
	c, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	go func() {
		select {
		case <-c.Done():
		case <-started:
			q.Command("next")
		}
	}()
	e := q.Stream(c, func(r io.Reader) error { _, e := io.CopyN(io.Discard, r, 8*417); return e })
	tr, pos := q.Current()
	if e != nil || tr.ID != "y" || pos <= 0 {
		t.Fatal(e, tr, pos)
	}
	saved := q.Bookmark()
	q.Command("restart")
	_, p := saved.Current()
	if p != pos || saved.offset <= 0 {
		t.Fatal("bookmark", p, pos)
	}
	if e := saved.Stream(c, func(r io.Reader) error { _, e := io.CopyN(io.Discard, r, 417); return e }); e != nil {
		t.Fatal(e)
	}
}
func TestOrionRejectInvalidStream(t *testing.T) {
	q := newQueue([]Track{{ID: "x"}}, func(c context.Context, tr Track, at int64) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("<html>login required</html>")), nil
	})
	if q.Stream(t.Context(), func(r io.Reader) error { _, e := io.Copy(io.Discard, r); return e }) == nil {
		t.Fatal("invalid")
	}
}
