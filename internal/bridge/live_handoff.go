package bridge

import (
	"context"
	"errors"
	"strings"
	"time"

	"quasarbridge/internal/dialogue"
	"quasarbridge/internal/reply"
	"quasarbridge/internal/sound"
)

// Live has no pending native request to approve. Resolve an explicit
// music command using the same model and MCP set as a speaker request.
// Never use generated speech, an arbitrary URL or a native handoff as audio.
func LiveMusic(ctx context.Context, r Resolver, text string) (sound.Request, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	ctx = reply.WithPolicy(dialogue.WithSpeaker(ctx, "orion-live-music"))
	ctx = sound.WithMediaInput(ctx, text)
	var ticket sound.Request
	ctx = sound.WithPlayer(ctx, func(c context.Context, v sound.Request) error {
		if c.Err() != nil {
			return c.Err()
		}
		if ticket.URL != "" || v.Command != "" || v.Sound != "" || v.StreamID == "" || !strings.HasPrefix(v.URL, "http://127.0.0.1:8443/orion-media/") {
			return errors.New("invalid live media")
		}
		ticket = v
		return nil
	})
	result, err := r.Resolve(ctx, text)
	if err != nil {
		return sound.Request{}, err
	}
	if ctx.Err() != nil {
		return sound.Request{}, ctx.Err()
	}
	if result.Route != "llm" || ticket.URL == "" || !reply.MediaStart(ctx) {
		return sound.Request{}, errors.New("no playable live media")
	}
	return ticket, nil
}
