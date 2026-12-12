package main

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestStopQueueFull(t *testing.T) {
	var disabled *stopListener
	if err := disabled.send(block{}); err != nil {
		t.Fatal(err)
	}
	l := &stopListener{queue: make(chan block, 1)}
	if err := l.send(block{}); err != nil {
		t.Fatal(err)
	}
	if err := l.send(block{}); err == nil {
		t.Fatal("dropped audio")
	}
}

func TestStopSynthetic(t *testing.T) {
	// Only opt-in, synthetic, headerless S16_LE 16 kHz mono fixtures.
	other, command := os.Getenv("ORION_TEST_OTHER"), os.Getenv("ORION_TEST_STOP")
	if other == "" || command == "" {
		t.Skip("requires Orion and two synthetic fixtures")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	l, err := listenForStop(ctx, cancel)
	if err != nil || l == nil {
		t.Fatalf("listener unavailable: %v", err)
	}
	defer l.close()
	send := func(path string, positive bool) {
		raw, err := os.ReadFile(path)
		if err != nil || len(raw) < 3200 || len(raw) > 320000 {
			t.Fatal("bad fixture")
		}
		raw = append(raw, make([]byte, 64000)...)
		start := time.Now()
		for i := 0; i+320 <= len(raw); i += 320 {
			var b block
			copy(b[:], raw[i:i+320])
			if err := l.send(b); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ctx.Done():
				if !positive || !l.matched.Load() {
					t.Fatal("unexpected stop")
				}
				return
			case <-time.After(time.Until(start.Add(time.Duration(i/320+1) * 10 * time.Millisecond))):
			}
		}
		if positive {
			t.Fatal("missed termination")
		}
	}
	send(other, false)
	send(command, true)
}
