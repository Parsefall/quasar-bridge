package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// Orion's top ring is a single 36-pixel BGR scan line. Never use the
// front display, ambilight or global brightness as a fallback.
type ringFrame [36 * 3]byte

func liveFrame(speaking bool) (f ringFrame) {
	for i := 0; i < len(f); i += 3 {
		if speaking {
			f[i], f[i+1], f[i+2] = 90, 45, 10
		} else {
			f[i], f[i+1], f[i+2] = 44, 64, 3
		}
	}
	return
}

type ringIO interface {
	io.ReaderAt
	io.WriterAt
}

type liveRing struct {
	fb   ringIO
	last ringFrame
}

func (r *liveRing) show(next ringFrame) error {
	var current ringFrame
	if _, err := r.fb.ReadAt(current[:], 0); err != nil {
		return err
	}
	// Yield to system animations, especially mute and volume. Never erase
	// somebody else's frame on shutdown or replay a stale snapshot.
	if current != r.last && current != (ringFrame{}) {
		r.last = ringFrame{}
		return nil
	}
	if current != next {
		n, err := r.fb.WriteAt(next[:], 0)
		if err != nil {
			return err
		}
		if n != len(next) {
			return io.ErrShortWrite
		}
	}
	r.last = next
	return nil
}

func openRing() (*os.File, error) {
	for name, want := range map[string]string{
		"name": "ring", "virtual_size": "36,1", "bits_per_pixel": "24", "stride": "108",
	} {
		b, err := os.ReadFile("/sys/class/graphics/fb2/" + name)
		if err != nil || strings.TrimSpace(string(b)) != want {
			return nil, errors.New("unexpected Orion ring format")
		}
	}
	f, err := os.OpenFile("/dev/fb2", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		f.Close()
		return nil, errors.New("expected Orion ring device")
	}
	return f, nil
}

func startRing(ctx context.Context, abort context.CancelCauseFunc) (func(), error) {
	fb, err := openRing()
	if err != nil {
		return nil, err
	}
	r := liveRing{fb: fb}
	if err := r.show(liveFrame(false)); err != nil {
		fb.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer fb.Close()
		defer r.show(ringFrame{})
		ticker := time.NewTicker(120 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := checkMute(); err != nil {
					abort(err)
					return
				}
				flag, _ := os.ReadFile(outputFlag)
				if err := r.show(liveFrame(strings.TrimSpace(string(flag)) == "block")); err != nil {
					abort(err)
					return
				}
			}
		}
	}()
	return func() { cancel(); <-done }, nil
}
