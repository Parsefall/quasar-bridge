package assistant

import (
	"context"
	"net/http/httptest"
	"os"
	"quasarbridge/internal/sound"
	"quasarbridge/internal/stationaudio"
	"strings"
	"testing"
	"time"
)

// Uses a synthetic firmware request and consumes only a few seconds of
// public audio in memory. Never opens ALSA, a browser or the user's profile.
func TestOrionStationQueue(t *testing.T) {
	if os.Getenv("ORION_STATION_QUEUE_TEST") != "1" {
		t.Skip("requires network and installed public media worker")
	}
	for _, name := range []string{"audius", "youtube"} {
		t.Run(name, func(t *testing.T) {
			c, stop := context.WithTimeout(t.Context(), 70*time.Second)
			defer stop()
			var play sound.Request
			c = sound.WithPlayer(c, func(_ context.Context, r sound.Request) error { play = r; return nil })
			var q *stationaudio.Queue
			var e error
			if name == "audius" {
				q, e = stationaudio.Audius(c, "piano")
			} else {
				q, e = stationaudio.YouTube(c, "Big Buck Bunny Blender Foundation")
			}
			if e != nil {
				t.Fatal(e)
			}
			defer StopMedia()
			if err := localStreams.openSource(c, nil, "", nil, "", q); err != nil {
				t.Fatal(err)
			}
			claim := func() chan struct{} {
				if !strings.HasPrefix(play.URL, "http://127.0.0.1:8443/orion-media/") {
					t.Fatal("not a local ticket")
				}
				req := httptest.NewRequestWithContext(c, "GET", play.URL, nil)
				req.RemoteAddr = "127.0.0.1:12"
				w := &notifiedRecorder{httptest.NewRecorder(), make(chan struct{}, 1)}
				done := make(chan struct{})
				go func() { defer close(done); localStreams.ServeHTTP(w, req) }()
				select {
				case <-w.first:
				case <-done:
					t.Fatal("no bytes")
				case <-c.Done():
					t.Fatal("timeout")
				}
				time.Sleep(650 * time.Millisecond)
				return done
			}
			closeCheck := func(done chan struct{}) {
				select {
				case <-done:
				case <-time.After(4 * time.Second):
					t.Fatal("stale worker")
				}
			}
			command := func(text string) {
				if _, ok := MediaCommand(sound.WithShortcut(c), text); !ok {
					t.Fatal("unhandled", text)
				}
			}
			done := claim()
			before := localStreams.snapshot(c)
			if before.Source != name || before.Title == "" || before.Status != "playing" || before.Position == nil || *before.Position <= 0 {
				t.Fatal("now playing")
			}
			command("пауза")
			closeCheck(done)
			parked := localStreams.snapshot(c)
			if parked.Status != "paused" || parked.Channel != before.Channel || parked.Title != before.Title {
				t.Fatal("bookmark")
			}
			command("продолжи")
			done = claim()
			now := localStreams.snapshot(c)
			if now.Title != before.Title || now.Position == nil || *now.Position <= *parked.Position {
				t.Fatal("resume")
			}
			command("что за трек сейчас играет")
			waitFor := func(pred func(playbackInfo) bool) {
				until := time.Now().Add(20 * time.Second)
				for time.Now().Before(until) && c.Err() == nil {
					p := localStreams.snapshot(c)
					if p.Source == name && p.Status == "playing" && p.Position != nil && *p.Position > 0 && p.Title != "" && pred(p) {
						return
					}
					time.Sleep(150 * time.Millisecond)
				}
				t.Fatal("no progress")
			}
			if name == "youtube" {
				command("перемотай вперед на десять секунд")
				waitFor(func(p playbackInfo) bool { return *p.Position >= 10 })
			}
			command("дальше")
			waitFor(func(p playbackInfo) bool { return p.Title != before.Title })
			command("назад")
			waitFor(func(p playbackInfo) bool { return p.Title == before.Title })
			command("стоп")
			closeCheck(done)
			if localStreams.snapshot(c).Source == name {
				t.Fatal("stale state")
			}
		})
	}
}
