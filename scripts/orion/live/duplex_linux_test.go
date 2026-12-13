package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestBargeInGain(t *testing.T) {
	a := new(echoPipe)
	frame := func(level int16, playing bool) int16 {
		var b block
		for i := range samples {
			binary.LittleEndian.PutUint16(b[i*2:], uint16(level))
		}
		a.bargeIn(&b, playing)
		return int16(binary.LittleEndian.Uint16(b[:]))
	}
	if frame(600, false) != 600 || frame(45, true) != 45 {
		t.Fatal("amplified idle or residual echo")
	}
	for range 4 {
		frame(400, true)
	}
	if v := frame(-400, true); v != -1120 {
		t.Fatalf("quiet speech: %d", v)
	}
	if frame(140, true) != 140 || frame(30000, true) != 30000 || frame(-32768, true) != -32768 {
		t.Fatal("changed noise or loud speech")
	}
	if frame(400, false) != 400 || a.boosted != 5 {
		t.Fatal("did not release gain")
	}
}

func TestNoConversationTimer(t *testing.T) {
	ctx, cancel := sessionContext(t.Context(), 0)
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("conversation timer")
	}
	cancel()
	if ctx.Err() == nil {
		t.Fatal("cancel ignored")
	}
	for _, s := range []string{"disconnected", "closed", "failed"} {
		if !badConnection(s) {
			t.Fatal(s)
		}
	}
	if badConnection("connected") || badConnection("completed") {
		t.Fatal("premature disconnect")
	}
}
func TestLocalEchoPath(t *testing.T) {
	if os.Getenv("ORION_TEST_SILENCE") != "1" {
		t.Skip("requires Orion device")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a, e := newEcho(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer a.close()
	c := exec.CommandContext(ctx, "/usr/bin/aplay", "-q", "-D", "default", "-t", "raw", "-f", "S16_LE", "-r", "48000", "-c", "2", "--period-size=960", "--buffer-size=3840", "-d", "2", "/dev/zero")
	c.Env = append(os.Environ(), "ALSA_CONFIG_PATH="+echoConf)
	c.Stderr = os.Stderr
	if e = c.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() {
		if c.ProcessState == nil {
			stop(c)
		}
	}()
	time.Sleep(260 * time.Millisecond)
	begin := time.Now()
	for i := range 145 {
		time.Sleep(time.Until(begin.Add(time.Duration(i) * 10 * time.Millisecond)))
		b, err := a.process(block{}, true)
		if err != nil {
			t.Fatal(i, err)
		}
		if b != (block{}) {
			t.Fatal("unexpected output")
		}
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	a.report()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.total < 195 || a.jumps > 5 {
		t.Fatal(fmt.Sprintf("clock drift total=%d jumps=%d", a.total, a.jumps))
	}
}
