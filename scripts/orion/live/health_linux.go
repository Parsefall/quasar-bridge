package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"
)

// These are device faults, not voice activity thresholds. Normal pauses have a
// noise floor. A dead channel or broken source can supply digital zeros forever.
var (
	errNoInput      = errors.New("no microphone signal")
	errNoPCM        = errors.New("no processed microphone signal")
	errNoUplink     = errors.New("no microphone signal at receiver")
	errNoPlayback   = errors.New("speaker reference missing")
	errDownlink     = errors.New("incoming audio stalled")
	errLink         = errors.New("connection lost")
	errFocus        = errors.New("playback focus released")
	errControl      = errors.New("control channel lost")
	errSession      = errors.New("voice session changed")
	errVoiceStartup = errors.New("voice connection timeout")
)

// The native assistant can take back focus while WebRTC is still connected.
// Always stop capture in that case, but keep the cause separate from network
// failures. The same applies to a client already shutting down.
func callState(s status, controlErr error, pid int) (bool, error) {
	if controlErr != nil || s.PID != pid {
		return false, errControl
	}
	if s.Phase == "idle" || s.Phase == "stopping" {
		return false, nil
	}
	if s.Phase != "active" || s.Calls != 1 || !s.Connected {
		return false, errSession
	}
	if s.Native.Focus != 1 {
		return false, errFocus
	}
	if badConnection(s.Audio.Connection.Peer) || badConnection(s.Audio.Connection.ICE) {
		return false, errLink
	}
	return true, nil
}

type micHealth struct {
	empty, silent int
}

func (h *micHealth) check(rawLevel float64, pcm block) error {
	if rawLevel < 0.25 {
		h.empty++
	} else {
		h.empty = 0
	}
	if pcm == (block{}) {
		h.silent++
	} else {
		h.silent = 0
	}
	if h.empty >= 180 {
		return errNoInput
	}
	if h.silent >= 300 {
		return errNoPCM
	}
	return nil
}

type streamProgress struct {
	start, lastSound, lastPacket, lastReceived time.Time
	received                                   int
	nonzero, packets                           int
}

func (p *streamProgress) check(now time.Time, s counters) error {
	if p.start.IsZero() {
		p.start = now
		p.lastSound = now
		p.lastPacket = now
	}
	// The native client receives a continuous RTP stream even during
	// listening. Arm this check only after observing sustained traffic.
	if s.Received > p.received {
		p.received = s.Received
		p.lastReceived = now
	}
	if p.received >= 250 && now.Sub(p.lastReceived) >= 8*time.Second {
		return errDownlink
	}
	if s.Sent > p.packets {
		p.packets = s.Sent
		p.lastPacket = now
	}
	if s.Nonzero > p.nonzero {
		p.nonzero = s.Nonzero
		p.lastSound = now
	}
	if now.Sub(p.lastPacket) >= 4*time.Second {
		return errLink
	}
	if now.Sub(p.lastSound) >= 5*time.Second {
		return errNoUplink
	}
	return nil
}

// Fixed labels and aggregate counters only. No raw client errors, speech,
// identity, tokens or history. Keep one volatile snapshot per conversation.
type callReport struct {
	Stage                                      string
	Retries                                    int
	Previous, Peer, ICE                        string
	Sent, Rejected, MaxGapMS                   int
	Reason                                     string
	Frames, Channel, Changes, Input, Processed int
	Received, MicFrames, MicNonzero, Audible   int
	Playback, Overlap, Boosted, Resync         int
	EchoLagMS, EchoCorrelation                 int
}

func (d *callReport) save() {
	if d == nil {
		return
	}
	const path = runtimeDir + "/orion-health.json"
	b, err := json.Marshal(d)
	if err == nil && os.WriteFile(path+".tmp", b, 0600) == nil {
		_ = os.Rename(path+".tmp", path)
	}
}
func (d *callReport) finish(err error) {
	switch {
	case errors.Is(err, errNoInput):
		d.Reason = "input_zero"
	case errors.Is(err, errNoPCM):
		d.Reason = "processed_zero"
	case errors.Is(err, errNoUplink):
		d.Reason = "receiver_zero"
	case errors.Is(err, errNoPlayback):
		d.Reason = "playback_missing"
	case errors.Is(err, errDownlink):
		d.Reason = "downlink_stalled"
	case errors.Is(err, errLink):
		d.Reason = "link_lost"
	case errors.Is(err, errFocus):
		d.Reason = "focus_released"
	case errors.Is(err, errControl):
		d.Reason = "control_unavailable"
	case errors.Is(err, errSession):
		d.Reason = "session_changed"
	case errors.Is(err, errMute):
		d.Reason = "mute"
	case errors.Is(err, errVoiceStartup):
		d.Reason = "connect_timeout"
	case errors.Is(err, context.Canceled):
		d.Reason = "cancelled"
	case err != nil && d.Reason == "":
		d.Reason = "failed"
	case err == nil && d.Reason == "":
		d.Reason = "closed"
	}
	d.save()
}
func (d *callReport) clientResult(s status) {
	c := s.Audio
	if s.Phase == "idle" {
		c = s.Last
	}
	d.Received = c.Received
	d.Sent, d.Rejected, d.MaxGapMS = c.Sent, c.Rejected, c.MaxGapMS
	d.Peer, d.ICE = linkLabel(c.Connection.Peer), linkLabel(c.Connection.ICE)
	d.MicFrames = c.Microphone
	d.MicNonzero = c.Nonzero
	d.Audible = c.Audible
	switch s.Error {
	case "voice_daily_limit_reached", "voice_server_error", "voice_server_internal_error", "voice_server_upstream_error", "voice_session_ended", "native_focus_not_ready", "voice_not_connected", "webrtc_connect_timeout", "ice_gather_timeout", "station_agent_unavailable", "chat_account_mismatch", "chat_limit", "https_transport_28", "https_transport_6", "https_transport_7", "http_401", "http_403", "http_429":
		d.Reason = s.Error
	default:
		if s.Error != "" {
			d.Reason = "client_error"
		}
	}
}
