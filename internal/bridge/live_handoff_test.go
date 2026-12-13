package bridge

import (
	"context"
	"quasarbridge/internal/reply"
	"quasarbridge/internal/sound"
	"testing"
)

func TestOrionLiveHandoff(t *testing.T) {
	for _, test := range []struct {
		url        string
		marked, ok bool
	}{
		{"http://127.0.0.1:8443/orion-media/ticket.mp3", true, true},
		{"http://127.0.0.1:8443/orion-media/ticket.mp3", false, false},
		{"https://example.org/", true, false},
		{"", true, false},
	} {
		req, err := LiveMusic(t.Context(), resolverFunc(func(ctx context.Context, s string) (Resolution, error) {
			if s != "включи наше радио" || sound.MediaInput(ctx) != s {
				t.Error("original request lost")
			}
			if test.marked {
				reply.MarkMediaStart(ctx)
			}
			err := sound.Play(ctx, sound.Request{URL: test.url, StreamID: "one"})
			return Resolution{Route: "llm", Answer: "Включаю."}, err
		}), "включи наше радио")
		if (err == nil) != test.ok || test.ok && req.URL != test.url {
			t.Fatal(req, err)
		}
	}
}
