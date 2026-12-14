package assistant

import (
	"context"
	"testing"
	"time"

	"quasarbridge/internal/dialogue"
	"quasarbridge/internal/sound"
)

func TestOrionAccountPrompt(t *testing.T) {
	p := loginOffer{}
	ctx := sound.WithPlayer(dialogue.WithSpeaker(t.Context(), "one"), func(context.Context, sound.Request) error { t.Fatal("playback"); return nil })
	count := 0
	answer := func(c context.Context, voice, owner string) bool {
		_, ok := p.answer(sound.WithMediaInput(c, voice), func() string { return owner }, func(context.Context) bool { count++; return true })
		return ok
	}
	if answer(ctx, "да", "A") {
		t.Fatal("not asked")
	}
	p.ask(ctx, "A", true)
	if answer(sound.SimulateMedia(ctx), "да", "A") || answer(sound.WithShortcut(ctx), "да", "A") || answer(dialogue.WithSpeaker(ctx, "two"), "да", "A") {
		t.Fatal("not the speaker")
	}
	if !answer(ctx, "Нет, не надо", "A") || answer(ctx, "да", "A") {
		t.Fatal("decline")
	}
	p.ask(ctx, "A", false)
	answer(ctx, "да", "B")
	p.ask(ctx, "A", false)
	p.deadline = time.Now().Add(-1 * time.Second)
	answer(ctx, "да", "A")
	p.ask(ctx, "A", true)
	answer(ctx, "да открой сайт example.org", "A")
	answer(ctx, "да", "A")
	if count != 0 {
		t.Fatal("unexpected browser")
	}
	p.ask(ctx, "A", true)
	if !answer(ctx, "Алиса, да, открой", "A") || answer(ctx, "да", "A") || count != 1 {
		t.Fatal("one explicit confirmation required")
	}
}
