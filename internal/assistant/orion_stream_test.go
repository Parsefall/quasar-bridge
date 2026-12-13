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

type notifiedRecorder struct {
	*httptest.ResponseRecorder
	first chan struct{}
}

func (w *notifiedRecorder) Write(b []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(b)
	select {
	case w.first <- struct{}{}:
	default:
	}
	return n, err
}

func TestOrionStreamDesktopStop(t *testing.T) {
	pc, relay := net.Pipe()
	defer relay.Close()
	defer pc.Close()
	p := streamPrefix + "fixture.mp3"
	m := &mediaStreams{current: &streamTicket{path: p, pc: pc, timer: time.NewTimer(time.Hour)}}
	w := &notifiedRecorder{httptest.NewRecorder(), make(chan struct{}, 1)}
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
	select {
	case <-w.first:
	case <-time.After(time.Second):
		t.Fatal("missing first block")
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

func TestOrionSeekCommandsRequireActiveYouTube(t *testing.T) {
	for _, s := range []string{"Алиса, перемотай на начало раунда!", "на начало куплета", "перемотай на 1:38", "следующий раунд", "перейди на следующее выступление", "вперёд на тридцать секунд", "включи второй раунд", "перейди к началу музыки", "начни сначала", "пропусти заставку"} {
		if mediaSeekText(s) == "" {
			t.Errorf("not recognized %s", s)
		}
		if _, handled := SeekMedia(t.Context(), s); handled {
			t.Errorf("took control of inactive player for %s", s)
		}
	}
	for _, s := range []string{"дальше", "как перемотать куплет", "не перемотай на начало", "перейди к вопросу", "включи группу крови", "скажи следующий раунд", "сколько длится раунд", "первый закон Ньютона", "вернись к задаче"} {
		if mediaSeekText(s) != "" {
			t.Errorf("accidental control %s", s)
		}
	}
}

func TestOrionLiveTicketEndsOnStop(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	timer := time.AfterFunc(time.Minute, func() { t.Error("unclaimed") })
	defer timer.Stop()
	m := &mediaStreams{current: &streamTicket{path: "/orion-media/single", pc: a, timer: timer}}
	req := sound.Request{URL: "http://127.0.0.1:8443/orion-media/single"}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	ready := make(chan struct{})
	go func() {
		done <- m.playLiveTicket(ctx, req, func(c context.Context, r io.Reader) error {
			close(ready)
			<-c.Done()
			return c.Err()
		})
	}()
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	var start [1]byte
	if _, e := io.ReadFull(b, start[:]); e != nil || start[0] != 'S' {
		t.Fatal(e)
	}
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("no decoder")
	}
	if e := m.playLiveTicket(ctx, req, nil); e == nil {
		t.Fatal("ticket reused")
	}
	m.mu.Lock()
	m.closeLocked()
	m.mu.Unlock()
	select {
	case <-ctx.Done():
		t.Fatal("stop did not cancel local playback")
	case e := <-done:
		if e != context.Canceled {
			t.Fatal(e)
		}
	}
	if e := m.playLiveTicket(ctx, req, nil); e == nil {
		t.Fatal("expired ticket")
	}
}
