package main

import (
	"context"
	"testing"
	"time"
)

func TestAudioLossDuringHealthyUplink(t *testing.T) {
	var p streamProgress
	now := time.Now()
	for i := 1; i <= 360; i++ {
		if err := p.check(now.Add(time.Duration(i)*time.Second), counters{Sent: i * 50, Received: i * 50, Nonzero: i}); err != nil {
			t.Fatal(i, err)
		}
	}
	for i := 361; i <= 368; i++ {
		err := p.check(now.Add(time.Duration(i)*time.Second), counters{Sent: i * 50, Received: 18000, Nonzero: i})
		if (i == 368) != (err == errDownlink) {
			t.Fatal(i, err)
		}
	}
}
func TestReconnectOnlyBrokenTransport(t *testing.T) {
	s := status{Phase: "active", Connected: true, Login: true, PID: 42, Calls: 1}
	s.Native.Focus = 1
	if !retryVoice(s, 42, 1, errDownlink) || !retryVoice(s, 42, 1, errLink) {
		t.Fatal("transport")
	}
	for _, cause := range []error{errFocus, errMute, errSession, context.Canceled, nil, errControl} {
		if retryVoice(s, 42, 1, cause) {
			t.Fatal(cause)
		}
	}
	s.Phase = "idle"
	if retryVoice(s, 42, 1, nil) {
		t.Fatal("clean exit")
	}
	s.Last.Connection.Peer = "failed"
	if !retryVoice(s, 42, 1, nil) {
		t.Fatal("failed connection")
	}
	for _, reason := range []string{"normal", "timeout", "client_request", "cap_reached", "error", "session_expired", "other"} {
		s.Last.ServerClose.Reason = reason
		if retryVoice(s, 42, 1, errLink) {
			t.Fatal(reason)
		}
	}
	s.Last.ServerClose.Reason = ""
	s.Error = "voice_session_ended"
	if retryVoice(s, 42, 1, nil) {
		t.Fatal("server error")
	}
}
