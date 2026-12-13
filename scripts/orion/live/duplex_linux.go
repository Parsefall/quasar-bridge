package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

const echoPath = runtimeDir + "/speaker.pcm"
const echoConf = root + "/orion-asound.conf"

type block = [samples * 2]byte

// Keep the clock and jitter margin of the playback reader unchanged. Delay
// capture by three 10 ms blocks so Speex receives the reference before the
// corresponding echo. The queue belongs to one call and is never drained
// into the next call or after mute.
type captureDelay struct {
	frames [3]block
	next   int
}

func (d *captureDelay) push(in block) block {
	out := d.frames[d.next]
	d.frames[d.next] = in
	d.next = (d.next + 1) % len(d.frames)
	return out
}

type echoPipe struct {
	fifo                   *os.File
	worker                 *exec.Cmd
	input                  io.WriteCloser
	output                 io.ReadCloser
	mu                     sync.Mutex
	ring                   [48]block
	total, next            int64
	written                time.Time
	jumps, active, overlap int
	boosted                int
	gain                   float64
	delay                  captureDelay
	timing                 echoTiming
}

// Stereo 48 kHz reference -> 16 kHz mono. Uses the same 21-tap low-pass as capture.
func (a *echoPipe) readReference() {
	p := newProcessor()
	var src [samples * 3 * 4]byte
	for {
		if _, err := io.ReadFull(a.fifo, src[:]); err != nil {
			return
		}
		var out block
		for i := range samples {
			copy(p.delay[:], p.delay[3:])
			for j := range 3 {
				start := 4 * (i*3 + j)
				l := int16(binary.LittleEndian.Uint16(src[start:]))
				r := int16(binary.LittleEndian.Uint16(src[start+2:]))
				p.delay[len(p.delay)-3+j] = .5 * (float64(l) + float64(r))
			}
			var y float64
			for k, w := range p.coefs {
				y += w * p.delay[k]
			}
			binary.LittleEndian.PutUint16(out[2*i:], uint16(int16(min(32767, max(-32768, y)))))
		}
		a.mu.Lock()
		a.ring[a.total%48] = out
		a.total++
		a.written = time.Now()
		a.mu.Unlock()
	}
}

func newEcho(ctx context.Context) (*echoPipe, error) {
	// Parent is root-only and protected by the session lock.
	if fi, e := os.Lstat(echoPath); e == nil {
		if fi.Mode()&os.ModeNamedPipe == 0 {
			return nil, errors.New("unexpected speaker path")
		}
		if e = os.Remove(echoPath); e != nil {
			return nil, e
		}
	}
	if e := syscall.Mkfifo(echoPath, 0600); e != nil {
		return nil, e
	}
	fifo, e := os.OpenFile(echoPath, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	a := &echoPipe{fifo: fifo, worker: start(ctx, root+"/bin/orion-aec")}
	defer func() {
		if e != nil {
			a.close()
		}
	}()
	if a.input, e = a.worker.StdinPipe(); e != nil {
		return nil, e
	}
	if a.output, e = a.worker.StdoutPipe(); e != nil {
		return nil, e
	}
	if e = a.worker.Start(); e != nil {
		return nil, e
	}
	go a.readReference()
	return a, nil
}

func (a *echoPipe) close() {
	a.delay = captureDelay{}
	if a.input != nil {
		_ = a.input.Close()
	}
	if a.worker.Process != nil {
		stop(a.worker)
	}
	if a.output != nil {
		_ = a.output.Close()
	}
	_ = a.fifo.Close()
	_ = os.Remove(echoPath)
}

// A just-opened playback stream may still be filling its initial buffers.
// Wait for the reference before opening capture, never send uncancelled audio.
func (a *echoPipe) waitReady(ctx context.Context) error {
	limit := time.NewTimer(750 * time.Millisecond)
	defer limit.Stop()
	for {
		a.mu.Lock()
		ready := a.total >= 2 && time.Since(a.written) < 150*time.Millisecond
		a.mu.Unlock()
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-limit.C:
			return errNoPlayback
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (a *echoPipe) reference() (block, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.total < 2 || time.Since(a.written) > 180*time.Millisecond {
		return block{}, errNoPlayback
	}
	// Keep the digital reference just ahead of the sound arriving at the array.
	// The relative position, not the scheduling of a single read, must stay stable.
	if a.next == 0 || a.total-a.next > 11 || a.next >= a.total {
		if a.next != 0 {
			a.jumps++
		}
		a.next = max(0, a.total-5)
	}
	b := a.ring[a.next%48]
	a.next++
	return b, nil
}

func (a *echoPipe) process(in block, playing bool) (out block, e error) {
	ref, e := a.reference()
	if e != nil {
		return out, e
	}
	in = a.delay.push(in)
	a.timing.add(in, ref)
	var pair [samples * 4]byte
	copy(pair[:], in[:])
	copy(pair[samples*2:], ref[:])
	if _, e = a.input.Write(pair[:]); e != nil {
		return out, e
	}
	if _, e = io.ReadFull(a.output, out[:]); e != nil {
		return out, e
	}
	a.bargeIn(&out, playing)
	return out, nil
}

// Lift soft speech after echo cancellation during a reply. Never boost the
// raw microphone or the playback reference. Keep a dead band for residual
// echo, and limit gain by the actual peak of each 10 ms block.
func (a *echoPipe) bargeIn(out *block, playing bool) {
	if !playing {
		a.gain = 1
		return
	}
	a.active++
	var power int64
	peak := 1.0
	for i := range samples {
		v := int64(int16(binary.LittleEndian.Uint16(out[2*i:])))
		power += v * v
		peak = max(peak, math.Abs(float64(v)))
	}
	if power <= samples*160*160 {
		a.gain = 1
		return
	}
	a.overlap++
	target := min(2.8, 1800/math.Sqrt(float64(power)/samples))
	a.gain = max(1, min(27000/peak, target, max(1, a.gain)+0.5))
	if a.gain <= 1 {
		return
	}
	a.boosted++
	for i := range samples {
		v := int16(binary.LittleEndian.Uint16(out[2*i:]))
		binary.LittleEndian.PutUint16(out[2*i:], uint16(int16(math.Round(float64(v)*a.gain))))
	}
}

func (a *echoPipe) report() {
	a.mu.Lock()
	defer a.mu.Unlock()
	fmt.Printf("AEC reference=%d resync=%d playback=%d overlap=%d\n", a.total, a.jumps, a.active, a.overlap)
}
