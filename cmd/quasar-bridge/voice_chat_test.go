package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"quasarbridge/internal/reply"
)

func TestVoiceChatPhrases(t *testing.T) {
	for _, input := range []string{"Алиса, давай поболтаем!", "хочу поговорить", "Алиса давай поговорим.", "ДАВАЙ  ПОБАЗАРИМ", "го поговорим?", "включи голосовой чат", "открой голосовой чат", "запусти голосовой чат"} {
		if voiceAction(input) != "start" {
			t.Errorf("missed %q", input)
		}
	}
	if voiceAction("Алиса, закрой чат") != "stop" || voiceAction("Алиса, заверши чат!") != "stop" {
		t.Fatal("missed stop")
	}
	for _, input := range []string{"", "Алиса", "дальше", "не хочу поговорить", "хочу поговорить с врачом", "скажи давай поболтаем", "«давай поговорим»", "не закрой чат", "давай поговорим о погоде"} {
		if voiceAction(input) != "" {
			t.Errorf("unexpected action for %q", input)
		}
	}
}

func awaitVoiceEvent(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("missing event")
	}
}
func TestVoiceChatWaitsForPlayback(t *testing.T) {
	for _, action := range []string{"played", "cancel", "stop"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req := reply.WithPolicy(ctx)
			started := make(chan struct{})
			v := voiceChat{root: t.Context(), enabled: func() bool { return true }, delay: time.Hour,
				run: func(context.Context) error { close(started); return nil }}
			v.handle(req, "давай поговорим")
			v.mu.Lock()
			job := v.job
			v.mu.Unlock()
			reply.Delivered(req)
			select {
			case <-started:
				t.Fatal("took audio focus before playback finished")
			case <-time.After(25 * time.Millisecond):
			}
			switch action {
			case "played":
				reply.Played(req)
				awaitVoiceEvent(t, started)
			case "cancel":
				cancel()
			case "stop":
				v.handle(t.Context(), "заверши чат")
			}
			awaitVoiceEvent(t, job.done)
			if action != "played" {
				select {
				case <-started:
					t.Fatal("started after cancellation")
				default:
				}
			}
		})
	}
}

func TestVoiceChatLifetime(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	req := reply.WithPolicy(ctx)
	defer cancel()
	started := make(chan struct{})
	stopped := make(chan struct{})
	var enabled atomic.Bool
	enabled.Store(true)
	v := voiceChat{root: t.Context(), enabled: enabled.Load, run: func(call context.Context) error {
		if _, ok := call.Deadline(); ok {
			t.Error("unexpected conversation deadline")
		}
		close(started)
		<-call.Done()
		close(stopped)
		return nil
	}}
	if _, ok := v.handle(req, "давай поговорим"); !ok || v.status()["phase"] != "pending" {
		t.Fatal("expected pending")
	}
	v.mu.Lock()
	job := v.job
	v.mu.Unlock()
	select {
	case <-started:
		t.Fatal("started before delivery")
	default:
	}
	reply.Delivered(req)
	awaitVoiceEvent(t, started)
	cancel()
	if v.status()["phase"] != "running" {
		t.Fatal("expired with request")
	}
	if _, ok := v.handle(t.Context(), "давай побазарим"); !ok {
		t.Fatal("did not handle duplicate")
	}
	v.mu.Lock()
	same := v.job == job
	v.mu.Unlock()
	if !same {
		t.Fatal("duplicate job")
	}
	enabled.Store(false)
	if _, ok := v.handle(t.Context(), "закрой чат"); !ok {
		t.Fatal("missed stop")
	}
	awaitVoiceEvent(t, stopped)
	awaitVoiceEvent(t, job.done)
	if v.status()["phase"] != "idle" {
		t.Fatal("not idle")
	}
	if _, ok := v.handle(t.Context(), "давай поговорим"); ok {
		t.Fatal("opt-in required")
	}
}

func TestVoiceChatCancelledBeforeDelivery(t *testing.T) {
	for _, reason := range []string{"cancelled", "closed", "disabled", "shutdown"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			root, stop := context.WithCancel(t.Context())
			defer stop()
			req := reply.WithPolicy(ctx)
			var enabled atomic.Bool
			enabled.Store(true)
			v := voiceChat{root: root, enabled: enabled.Load, run: func(context.Context) error { t.Error("unexpected start"); return nil }}
			v.handle(req, "хочу поговорить")
			v.mu.Lock()
			job := v.job
			v.mu.Unlock()
			switch reason {
			case "cancelled":
				cancel()
			case "closed":
				v.handle(req, "закрой чат")
			case "disabled":
				enabled.Store(false)
			case "shutdown":
				stop()
			}
			reply.Delivered(req)
			awaitVoiceEvent(t, job.done)
			if v.status()["phase"] != "idle" {
				t.Fatal("stale job")
			}
		})
	}
}

func TestVoiceChatHandsOffAfterControllerExit(t *testing.T) {
	req, cancel := context.WithCancel(t.Context())
	defer cancel()
	req = reply.WithPolicy(req)
	var closed atomic.Bool
	v := voiceChat{root: t.Context(), enabled: func() bool { return true }, run: func(context.Context) error {
		defer closed.Store(true)
		return &liveCommand{text: "включи наше радио"}
	}}
	sent := make(chan struct{})
	_, ok := v.handleFrom(req, "давай поговорим", func(ctx context.Context, s string) error {
		if !closed.Load() || ctx.Err() != nil || s != "включи наше радио" {
			t.Error("early dispatch")
		}
		close(sent)
		return nil
	})
	if !ok {
		t.Fatal("not handled")
	}
	reply.Delivered(req)
	awaitVoiceEvent(t, sent)
}

type badLiveReader struct{}

func (badLiveReader) Read([]byte) (int, error) { panic("bad frame") }
func TestVoiceChatCorruptFrame(t *testing.T) {
	if _, err := (guardedAudio{badLiveReader{}}).Read(make([]byte, 100)); err == nil {
		t.Fatal("corrupt frame")
	}
}
