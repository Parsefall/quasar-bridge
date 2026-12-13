package main

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"quasarbridge/internal/reply"
)

// Shared by all connections to the same speaker. Only the native ASR path
// calls handle. The diagnostics panel has read-only access to the state.
type liveCommand struct{ text string }

func (*liveCommand) Error() string { return "live station command" }

type liveDispatch func(context.Context, string) error

type voiceChat struct {
	root    context.Context
	enabled func() bool
	run     func(context.Context) error
	delay   time.Duration
	mu      sync.Mutex
	job     *voiceJob
}

type voiceJob struct {
	cancel context.CancelFunc
	done   chan struct{}
	phase  string
}

func (v *voiceChat) status() map[string]any {
	v.mu.Lock()
	defer v.mu.Unlock()
	phase := "idle"
	if v.job != nil {
		phase = v.job.phase
	}
	return map[string]any{"enabled": v.enabled(), "phase": phase}
}

func voiceAction(text string) string {
	words := strings.Fields(strings.Trim(strings.ToLower(text), " \n\t\r.,!?…"))
	if len(words) > 0 && strings.TrimSuffix(words[0], ",") == "алиса" {
		words = words[1:]
	}
	switch strings.Join(words, " ") {
	case "давай поболтаем", "хочу поговорить", "давай поговорим", "давай побазарим", "го поговорим", "включи голосовой чат", "открой голосовой чат", "запусти голосовой чат":
		return "start"
	case "закрой чат", "заверши чат":
		return "stop"
	}
	return ""
}

func (v *voiceChat) handle(req context.Context, text string) (string, bool) {
	return v.handleFrom(req, text, nil)
}

func (v *voiceChat) handleFrom(req context.Context, text string, dispatch liveDispatch) (string, bool) {
	action := voiceAction(text)
	if action == "" || req.Err() != nil || v.root.Err() != nil {
		return "", false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	// Closing a running session must remain possible if the opt-in was removed.
	if action == "stop" && v.job != nil {
		v.job.phase = "stopping"
		v.job.cancel()
		return "Закрываю голосовой чат.", true
	}
	if !v.enabled() {
		return "", false
	}
	if action == "stop" {
		return "Голосовой чат уже закрыт.", true
	}
	if v.job != nil {
		return "Голосовой чат уже запущен.", true
	}

	// The ASR request expires after 90 seconds. Bind only the acknowledgement
	// to that request. The active call lives until explicitly closed or disconnected.
	ctx, cancel := context.WithCancel(v.root)
	job := &voiceJob{cancel: cancel, done: make(chan struct{}), phase: "pending"}
	v.job = job
	go v.conversation(ctx, req, job, dispatch)
	return "Открываю голосовой чат.", true
}

func (v *voiceChat) conversation(ctx, req context.Context, job *voiceJob, dispatch liveDispatch) {
	defer func() {
		job.cancel()
		v.mu.Lock()
		v.job = nil
		close(job.done)
		v.mu.Unlock()
	}()
	// Never start silently when TTS delivery fails or the request is cancelled.
	select {
	case <-ctx.Done():
		return
	case <-time.After(10 * time.Second):
		return
	case <-reply.DeliveryContext(req).Done():
	}
	// Opening the voice client takes audio focus away from Alice. Wait for
	// the speaker to drain the acknowledgement, with a fallback for firmware
	// that omits playback timestamps.
	select {
	case <-ctx.Done():
		return
	case <-req.Done():
		return
	case <-reply.PlaybackContext(req).Done():
	case <-time.After(v.delay):
	}
	v.mu.Lock()
	if ctx.Err() != nil || req.Err() != nil || !v.enabled() {
		v.mu.Unlock()
		return
	}
	job.phase = "running"
	v.mu.Unlock()
	slog.Info("voice_chat_start")
	err := v.run(ctx)
	if command, ok := err.(*liveCommand); ok && dispatch != nil && ctx.Err() == nil && v.enabled() {
		v.mu.Lock()
		job.phase = "handoff"
		v.mu.Unlock()
		err = dispatch(ctx, command.text)
		slog.Info("voice_chat_handoff", "ok", err == nil)
	}
	slog.Info("voice_chat_exit", "failed", err != nil && ctx.Err() == nil)
}

// An explicit wake-word request already has a real speaker request.
// Release the Live microphone and focus before answering through that path.
func (v *voiceChat) releaseForStation(ctx context.Context) error {
	v.mu.Lock()
	job := v.job
	if job != nil {
		job.phase = "stopping"
		job.cancel()
	}
	v.mu.Unlock()
	if job == nil {
		return nil
	}
	select {
	case <-job.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(6 * time.Second):
		return context.DeadlineExceeded
	}
}
