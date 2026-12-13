package main

import (
	"os"
	"testing"
	"time"
)

func TestRingOwnership(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "ring")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var off, system ringFrame
	system[2] = 250
	r := liveRing{fb: f}
	put := func(frame ringFrame) {
		t.Helper()
		if _, err := f.WriteAt(frame[:], 0); err != nil {
			t.Fatal(err)
		}
	}
	check := func(next, want ringFrame) {
		t.Helper()
		if err := r.show(next); err != nil {
			t.Fatal(err)
		}
		var got ringFrame
		if _, err := f.ReadAt(got[:], 0); err != nil || got != want {
			t.Fatalf("unexpected frame %v, %v", got, err)
		}
	}
	listen, speak := liveFrame(false), liveFrame(true)
	if listen == off || speak == off || listen == speak {
		t.Fatal("missing states")
	}
	put(system)
	check(listen, system)
	put(off)
	check(listen, listen)
	check(speak, speak)
	put(system)
	check(off, system)
	put(off)
	check(speak, speak)
	check(off, off)
}

func TestRingPreview(t *testing.T) {
	if os.Getenv("ORION_RING_PREVIEW") != "yes" {
		t.Skip("requires idle Orion, lights ring for 3 seconds")
	}
	if checkMute() != nil {
		t.Skip("mute")
	}
	if _, err := os.Lstat(micSocket); !os.IsNotExist(err) {
		t.Fatal("client busy")
	}
	fb, err := openRing()
	if err != nil {
		t.Fatal(err)
	}
	defer fb.Close()
	r := liveRing{fb: fb}
	var off ringFrame
	read := func() (f ringFrame) {
		if _, err := fb.ReadAt(f[:], 0); err != nil {
			t.Fatal(err)
		}
		return
	}
	if read() != off {
		t.Fatal("ring busy")
	}
	defer r.show(off)
	for i := 0; i < 30; i++ {
		frame := liveFrame(i >= 15)
		if checkMute() != nil {
			t.Fatal("mute")
		}
		if err := r.show(frame); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		if f := read(); f != frame {
			t.Fatalf("ring changed at %d: %v", i, f[:3])
		}
	}
	if err := r.show(off); err != nil || read() != off {
		t.Fatalf("cleanup: %v", err)
	}
}
