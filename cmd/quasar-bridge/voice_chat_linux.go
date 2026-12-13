package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const voiceDir = "/data/opt/alisa-standalone"
const voiceBinary = voiceDir + "/bin/orion-live"
const voiceFlag = voiceDir + "/orion-voice-enabled"

func newVoiceChat(ctx context.Context) *voiceChat {
	return &voiceChat{root: ctx, enabled: voiceEnabled, run: runVoiceChat, delay: 2500 * time.Millisecond}
}

func voiceEnabled() bool {
	if os.Geteuid() != 0 {
		return false
	}
	for _, dir := range []string{"/data", "/data/opt", voiceDir, voiceDir + "/bin"} {
		fi, err := os.Lstat(dir)
		if err != nil || !fi.IsDir() || fi.Mode().Perm()&0022 != 0 || fi.Sys().(*syscall.Stat_t).Uid != 0 {
			return false
		}
	}
	for _, p := range []string{voiceBinary, voiceFlag} {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != 0 {
			return false
		}
		if p == voiceBinary && fi.Mode().Perm()&0100 == 0 {
			return false
		}
		if p == voiceFlag && fi.Size() != 8 {
			return false
		}
	}
	flag, err := os.ReadFile(voiceFlag)
	return err == nil && string(flag) == "enabled\n"
}

func runVoiceChat(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, voiceBinary, "conversation")
	cmd.Dir = voiceDir
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=/root", "ORION_STATION_COMMANDS=1"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		if text, ok := strings.CutPrefix(line, "station-command "); ok && text != "" && len(text) <= 360 {
			return &liveCommand{text: text}
		}
	}
	return nil
}
