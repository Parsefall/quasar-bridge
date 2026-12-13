package main

import (
	"context"
	"testing"
	"time"
)

func TestVoiceFocusAndDisconnect(t *testing.T) {
	s := status{PID: 4, Phase: "active", Connected: true, Calls: 1}
	s.Native.Focus = 1
	if ok, err := callState(s, nil, 4); !ok || err != nil {
		t.Fatal("healthy session rejected")
	}
	s.Native.Focus = 0
	if ok, err := callState(s, nil, 4); ok || err != errFocus {
		t.Fatal("lost focus reported as link failure")
	}
	s.Native.Focus = 1
	s.Audio.Connection.Peer = "disconnected"
	if ok, err := callState(s, nil, 4); ok || err != errLink {
		t.Fatal("failed peer ignored")
	}
	s.Phase = "stopping"
	if ok, err := callState(s, nil, 4); ok || err != nil {
		t.Fatal("client stop reported as failure")
	}
	if ok, err := callState(s, nil, 5); ok || err != errControl {
		t.Fatal("stale client accepted")
	}
}
func TestDeadPath(t *testing.T) {
	var h micHealth
	var b block
	b[0] = 1
	for range 179 {
		if h.check(0, block{}) != nil {
			t.Fatal("premature")
		}
	}
	if h.check(0, b) != errNoInput {
		t.Fatal("dead array not detected")
	}
	h = micHealth{}
	for range 299 {
		if h.check(15, block{}) != nil {
			t.Fatal("premature")
		}
	}
	if h.check(15, block{}) != errNoPCM {
		t.Fatal("dead AEC not detected")
	}
	h = micHealth{}
	for range 12000 {
		if h.check(.5, b) != nil {
			t.Fatal("quiet signal failed")
		}
	}
}
func TestReceiverStuckAtSeven(t *testing.T) {
	var p streamProgress
	now := time.Now()
	for i := 0; i <= 6; i++ {
		e := p.check(now.Add(time.Duration(i)*time.Second), counters{Sent: 10 + 50*i, Microphone: 100 * i, Nonzero: 7})
		if (i >= 5) != (e == errNoUplink) {
			t.Fatalf("i=%d err=%v", i, e)
		}
	}
	p = streamProgress{}
	for i := 0; i < 500; i++ {
		if e := p.check(now.Add(time.Duration(i)*time.Second), counters{Sent: i, Nonzero: i}); e != nil {
			t.Fatal(e)
		}
	}
}
func TestWaitingForReference(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := new(echoPipe)
	cancel()
	if a.waitReady(ctx) != context.Canceled {
		t.Fatal("missed cancellation")
	}
	a.total = 5
	a.written = time.Now()
	if e := a.waitReady(t.Context()); e != nil {
		t.Fatal(e)
	}
}
func TestRedactedFailure(t *testing.T) {
	d := new(callReport)
	d.clientResult(status{Phase: "idle", Error: "arbitrary private message"})
	if d.Reason != "client_error" {
		t.Fatal("client error not redacted")
	}
}
