package main

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

// Use the regular speaker output, independent of the client's first 200 ms
// of playback. Do not start capture until the announcement has drained.
func announce(ctx context.Context) error {
	const cue = root + "/ready.pcm"
	fi, err := os.Lstat(cue)
	if os.IsNotExist(err) {
		return nil
	} // Other installations use the client's own cue.
	if err != nil || !fi.Mode().IsRegular() || fi.Sys().(*syscall.Stat_t).Uid != 0 || fi.Mode().Perm()&0022 != 0 || fi.Size() < 48000 || fi.Size() > 192000*4 || fi.Size()%4 != 0 {
		return errors.New("invalid ready cue")
	}
	if err := checkMute(); err != nil {
		return err
	}
	bounded, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	c := start(bounded, "/usr/bin/aplay", "-q", "-D", "speakers", "-t", "raw", "-f", "S16_LE", "-r", "48000", "-c", "2", "--period-size=960", "--buffer-size=3840", cue)
	c.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=/root", "XDG_RUNTIME_DIR=/run/pipewire", "PIPEWIRE_RUNTIME_DIR=/run/pipewire"}
	if err := c.Run(); err != nil {
		return errors.New("ready cue failed")
	}
	return checkMute()
}
