package assistant

import (
	"context"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"quasarbridge/internal/sound"
)

func TestOrionStreamTicket(t *testing.T) {
	m := &mediaStreams{}
	var u string
	c := sound.WithPlayer(t.Context(), func(_ context.Context, r sound.Request) error { u = r.URL; return nil })
	if err := m.start(c, &radioCatalog[0], ""); err != nil {
		t.Fatal(err)
	}
	defer func() { m.mu.Lock(); m.closeLocked(); m.mu.Unlock() }()
	for _, tc := range []struct {
		addr, verb, uri string
		status          int
	}{
		{"127.0.0.1:73", "HEAD", u, 200},
		{"192.0.2.9:73", "GET", u, 404},
		{"127.0.0.1:73", "HEAD", u + "z", 404},
		{"127.0.0.1:73", "POST", u, 404},
	} {
		r := httptest.NewRequest(tc.verb, tc.uri, nil)
		r.RemoteAddr = tc.addr
		w := httptest.NewRecorder()
		m.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("%+v => %d", tc, w.Code)
		}
	}
	old := m.current
	if err := m.start(c, &radioCatalog[1], ""); err != nil {
		t.Fatal(err)
	}
	m.retire(old)
	if m.current == nil || m.current.path == old.path {
		t.Fatal("stale close removed active ticket")
	}
}

func TestOrionStreamDesktopStop(t *testing.T) {
	pc, relay := net.Pipe()
	defer relay.Close()
	defer pc.Close()
	p := streamPrefix + "fixture.mp3"
	m := &mediaStreams{current: &streamTicket{path: p, pc: pc, timer: time.NewTimer(time.Hour)}}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", p, nil)
	r.RemoteAddr = "127.0.0.1:91"
	done := make(chan struct{})
	go func() { defer close(done); m.ServeHTTP(w, r) }()
	relay.SetDeadline(time.Now().Add(2 * time.Second))
	var ack [1]byte
	if _, err := io.ReadFull(relay, ack[:]); err != nil || ack[0] != 'S' {
		t.Fatal(err)
	}
	if _, err := io.WriteString(relay, "MP3 payload"); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.closeLocked()
	m.mu.Unlock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stop left stream open")
	}
	if !strings.Contains(w.Body.String(), "MP3 payload") || m.current != nil {
		t.Fatal(w.Body.String())
	}
}
