package main

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// This test has no network client, produces only silent playback, and reports
// aggregate counts. Opt in only with the speaker owner's permission.
func TestLocalSignalPath(t *testing.T) {
	if os.Getenv("ORION_LOCAL_SIGNAL_TEST") != "yes" {
		t.Skip("requires explicit local microphone test")
	}
	lock, err := os.OpenFile(runtimeDir+"/orion.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil || checkMute() != nil {
		t.Fatal("busy or muted")
	}
	if _, err := os.Lstat(micSocket); !os.IsNotExist(err) {
		t.Fatal("receiver present")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	echo, e := newEcho(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer echo.close()
	c := exec.CommandContext(ctx, "/usr/bin/aplay", "-q", "-D", "default", "-t", "raw", "-f", "S16_LE", "-r", "48000", "-c", "2", "--period-size=960", "--buffer-size=3840", "-d", "4", "/dev/zero")
	c.Env = []string{"ALSA_CONFIG_PATH=" + echoConf, "XDG_RUNTIME_DIR=/run/pipewire", "PIPEWIRE_RUNTIME_DIR=/run/pipewire", "PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=/root"}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer stop(c)
	time.Sleep(300 * time.Millisecond)
	if checkMute() != nil {
		t.Fatal(errMute)
	}
	rec := micRecorder(ctx)
	pipe, e := rec.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	defer pipe.Close()
	if err := rec.Start(); err != nil {
		t.Fatal(err)
	}
	defer stop(rec)
	var raw [rawSize]byte
	var source micReader
	p := newProcessor()
	var before, after, active int
	for i := 0; i < 250; i++ {
		if e := source.read(pipe, &raw); e != nil {
			t.Fatal(e)
		}
		if checkMute() != nil {
			t.Fatal(errMute)
		}
		b, level := p.frame(&raw)
		if b != (block{}) {
			before++
		}
		if level > 5 {
			active++
		}
		clean, e := echo.process(b, false)
		if e != nil {
			t.Fatal(e)
		}
		if clean != (block{}) {
			after++
		}
	}
	t.Logf("frames=250 channel=%d signal=%d before=%d after=%d peak=%.0f", p.selected, active, before, after, p.max)
	if before < 150 || after < 50 {
		t.Fatal("little or no input")
	}
}
