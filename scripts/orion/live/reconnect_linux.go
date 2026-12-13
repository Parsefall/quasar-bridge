package main

import (
	"context"
	"errors"
	"time"
)

var errVoiceWrite = errors.New("voice input unavailable")

func linkLabel(s string) string {
	switch s {
	case "new", "connecting", "checking", "connected", "completed", "disconnected", "failed", "closed":
		return s
	}
	return ""
}

// Do not reopen on a goodbye (including quota), local close, focus loss,
// worker failure, mute or an ambiguous idle state. Only repair transport.
func retryVoice(s status, pid, attempt int, cause error) bool {
	if !s.Connected || !s.Login || s.PID != pid || s.Calls != attempt || s.Error != "" || s.Audio.ServerClose.Reason != "" || s.Last.ServerClose.Reason != "" {
		return false
	}
	if s.Phase == "idle" {
		return s.Last.Connection.Peer == "failed" || s.Last.Connection.ICE == "failed" || s.Last.Connection.ICE == "disconnected"
	}
	if s.Phase != "active" || s.Native.Focus != 1 {
		return false
	}
	return errors.Is(cause, errDownlink) || errors.Is(cause, errLink) || (errors.Is(cause, errVoiceWrite) && badConnection(s.Audio.Connection.ICE))
}

// Mic recorder has exited. Keep the hardware mute watcher and ring alive.
// Only reconnect to the current chat in this same daemon. Never resend audio.
func resumeVoice(parent context.Context, pid, attempt int, echo *echoPipe, d *callReport) error {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	closing, opening := false, false
	for ctx.Err() == nil {
		if e := checkMute(); e != nil {
			return e
		}
		s, e := control(ctx, "status")
		if e != nil || s.PID != pid || !s.Connected || !s.Login || s.Error != "" || s.Last.ServerClose.Reason != "" || s.Audio.ServerClose.Reason != "" {
			return errSession
		}
		if opening {
			if s.Calls == attempt && s.Phase == "active" && s.Native.Focus == 1 {
				if err := echo.waitReady(ctx); err != nil {
					return err
				}
				if err := announce(ctx); err != nil {
					return err
				}
				if err := echo.waitReady(ctx); err != nil {
					return err
				}
				echo.delay = captureDelay{}
				d.Stage = "active"
				d.save()
				return nil
			}
			if s.Calls > attempt || (s.Calls == attempt && s.Phase == "idle") {
				return errSession
			}
		} else if s.Calls != attempt-1 {
			return errSession
		} else if s.Phase == "idle" {
			if !closing && !retryVoice(s, pid, attempt-1, nil) {
				return errSession
			}
			if _, e := control(ctx, "open"); e != nil {
				return e
			}
			opening = true
		} else if s.Phase == "active" && !closing {
			if s.Native.Focus != 1 {
				return errFocus
			}
			if _, e := control(ctx, "close"); e != nil {
				return e
			}
			closing = true
		} else if !closing {
			return errSession
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return ctx.Err()
}
