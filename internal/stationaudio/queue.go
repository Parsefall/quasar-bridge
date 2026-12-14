package stationaudio

import (
	"bufio"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"sync"
	"time"
)

// A paused queue keeps position, metadata and the short-lived public
// stream URL in memory. It owns no open connections or child processes.
type Track struct {
	ID, Title, Artist string
	Seconds           int
}
type opener func(context.Context, Track, int64) (io.ReadCloser, error)
type Queue struct {
	owner      string
	video      bool
	meta       *video
	mu         sync.Mutex
	list       []Track
	order      []int
	index      int
	repeat     bool
	offset     int64
	elapsed    time.Duration
	open       opener
	generation uint64
	cancel     context.CancelFunc
}

func newQueue(list []Track, open opener) *Queue {
	q := &Queue{list: list, open: open}
	for i := range list {
		q.order = append(q.order, i)
	}
	return q
}
func (q *Queue) current() Track { return q.list[q.order[q.index]] }
func (q *Queue) Current() (Track, float64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.current(), q.elapsed.Seconds()
}

func (q *Queue) Bookmark() *Queue {
	q.mu.Lock()
	defer q.mu.Unlock()
	return &Queue{owner: q.owner, video: q.video, meta: q.meta, list: append([]Track(nil), q.list...), open: q.open, index: q.index, order: append([]int(nil), q.order...), repeat: q.repeat, offset: q.offset, elapsed: q.elapsed}
}

func (q *Queue) Command(action string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	switch action {
	case "next":
		if q.index+1 == len(q.order) {
			return false
		}
		q.index++
	case "previous":
		if q.index == 0 {
			return false
		}
		q.index--
	case "restart":
	case "repeat", "normal":
		q.repeat = action == "repeat"
		return true
	case "ordered", "shuffle":
		cur := q.order[q.index]
		for i := range q.order {
			q.order[i] = i
		}
		q.index = cur
		if action == "shuffle" {
			q.order[0], q.order[cur] = q.order[cur], 0
			q.index = 0
			rand.Shuffle(len(q.order)-1, func(i, j int) { q.order[i+1], q.order[j+1] = q.order[j+1], q.order[i+1] })
		}
		return true
	default:
		return false
	}
	q.jump(0)
	return true
}

// Feed the existing MP3 sink directly. The pipe prevents read-ahead on a
// long queue. Close the reader even if a decoder stops before the last byte.
func (q *Queue) Stream(parent context.Context, consume func(io.Reader) error) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	r, w := io.Pipe()
	done := make(chan error, 1)
	go func() {
		e := q.run(ctx, w)
		w.CloseWithError(e)
		done <- e
	}()
	defer r.Close()
	e := consume(r)
	cancel()
	r.Close()
	copyErr := <-done
	if e != nil {
		return e
	}
	if parent.Err() != nil {
		return parent.Err()
	}
	if errors.Is(copyErr, context.Canceled) || errors.Is(copyErr, io.ErrClosedPipe) {
		return nil
	}
	return copyErr
}

func (q *Queue) run(ctx context.Context, w io.Writer) error {
	for ctx.Err() == nil {
		q.mu.Lock()
		tr, at, gen := q.current(), q.offset, q.generation
		child, stop := context.WithCancel(ctx)
		q.cancel = stop
		q.mu.Unlock()
		watchdog := time.AfterFunc(26*time.Second, stop)
		var src io.ReadCloser
		var err error
		if q.video {
			src, err = q.openVideo(child, tr, gen)
		} else {
			src, err = q.open(child, tr, at)
		}
		if err == nil {
			err = q.copyFrames(child, gen, w, src, watchdog)
			src.Close()
		}
		watchdog.Stop()
		stop()
		q.mu.Lock()
		q.cancel = nil
		changed := q.generation != gen
		if !changed && err == nil {
			if !q.repeat {
				if q.video || q.index+1 == len(q.order) {
					q.mu.Unlock()
					return nil
				}
				q.index++
			}
			q.offset = 0
			q.elapsed = 0
		}
		q.mu.Unlock()
		if !changed && err != nil {
			return err
		}
	}
	return ctx.Err()
}

// MPEG Layer III frame lengths including optional padding. Validate the
// source before forwarding application/octet-stream to the audio path.
func frame(header []byte) (int, time.Duration) {
	if len(header) < 4 || header[0] != 255 || header[1]&0xe6 != 0xe2 {
		return 0, 0
	}
	ver := (header[1] >> 3) & 3
	i, j := header[2]>>4, (header[2]>>2)&3
	if ver == 1 || i == 0 || i == 15 || j == 3 {
		return 0, 0
	}
	hz := [3]int{44100, 48000, 32000}[j]
	rate := [15]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}[i]
	samples := 1152
	if ver != 3 {
		hz /= 2
		if ver == 0 {
			hz /= 2
		}
		rate = [15]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}[i]
		samples = 576
	}
	return samples*125*rate/hz + int((header[2]>>1)&1), time.Duration(samples) * time.Second / time.Duration(hz)
}

func (q *Queue) copyFrames(ctx context.Context, gen uint64, out io.Writer, src io.Reader, watch *time.Timer) error {
	r := bufio.NewReaderSize(src, 32768)
	var batch [8192]byte
	n, lost := 0, 0
	var pending, played time.Duration
	var base time.Time
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, e := r.Peek(4)
		if e != nil && !errors.Is(e, io.EOF) {
			return e
		}
		if e == nil && base.IsZero() && lost == 0 && string(h[:3]) == "ID3" {
			tag, e := r.Peek(10)
			if e != nil {
				return errMedia
			}
			count := 0
			for _, v := range tag[6:10] {
				if v > 127 {
					return errMedia
				}
				count = count*128 + int(v)
			}
			if count > 512<<10 {
				return errMedia
			}
			lost = 10 + count
			if _, e = r.Discard(lost); e != nil {
				return errMedia
			}
			continue
		}
		length, duration := frame(h)
		if e == nil && length == 0 {
			if lost >= (512<<10)+4096 {
				return errMedia
			}
			if _, e = r.Discard(1); e != nil {
				return e
			}
			lost++
			continue
		}
		if e == nil && n+length <= len(batch) && pending < 140*time.Millisecond {
			if _, e = io.ReadFull(r, batch[n:n+length]); e != nil {
				return errMedia
			}
			n += length
			pending += duration
			if base.IsZero() {
				base = time.Now()
			}
			continue
		}
		if n == 0 {
			if base.IsZero() {
				return errMedia
			}
			return nil
		}
		// Keep the firmware primed but do not send the entire song ahead.
		if delay := time.Until(base.Add(played - 1100*time.Millisecond)); delay > 0 {
			timer.Reset(delay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := out.Write(batch[:n]); err != nil {
			return err
		}
		watch.Reset(17 * time.Second)
		q.mu.Lock()
		if gen != q.generation {
			q.mu.Unlock()
			return context.Canceled
		}
		q.offset += int64(n + lost)
		q.elapsed += pending
		if q.video && q.meta != nil {
			if q.owner != "" && q.meta.Duration > 0 && q.elapsed >= 3*time.Second {
				remember(q.owner, q.meta.ID, min(100, int(100*q.elapsed.Seconds()/float64(q.meta.Duration))))
			}
			if t := q.meta.after(q.elapsed.Seconds()); t > q.elapsed.Seconds() {
				q.jump(t)
			}
		}
		q.mu.Unlock()
		played += pending
		n, lost, pending = 0, 0, 0
		if e != nil {
			return nil
		}
	}
}
