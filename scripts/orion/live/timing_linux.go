package main

import (
	"encoding/binary"
	"math"
)

// Compare 10 ms energy envelopes before cancellation. Only the time of the
// strongest correlation and its strength go into the diagnostic snapshot.
// Positive lag means the reference leads the echo, as required by Speex.
const lagRange = 12

type echoTiming struct {
	mic, ref      [2*lagRange + 1]float64
	moments       [2*lagRange + 1]struct{ x, y, xx, yy, xy float64 }
	frames, count int
}

func blockRMS(frame *block) float64 {
	var energy float64
	for i := range samples {
		v := float64(int16(binary.LittleEndian.Uint16(frame[2*i:])))
		energy += v * v
	}
	return math.Sqrt(energy / samples)
}

func (t *echoTiming) add(mic, ref block) {
	copy(t.mic[:], t.mic[1:])
	copy(t.ref[:], t.ref[1:])
	t.mic[len(t.mic)-1] = blockRMS(&mic)
	t.ref[len(t.ref)-1] = blockRMS(&ref)
	t.frames++
	if t.frames < len(t.ref) {
		return
	}
	// Avoid accumulating pauses with no playback.
	peak := 0.0
	for _, v := range t.ref {
		peak = max(peak, v)
	}
	if peak < 32 {
		return
	}
	t.count++
	x := t.mic[lagRange]
	for i, y := range t.ref {
		m := &t.moments[i]
		m.x += x
		m.y += y
		m.xx += x * x
		m.yy += y * y
		m.xy += x * y
	}
}

func (t *echoTiming) estimate() (int, int) {
	if t.count < 100 {
		return 0, 0
	}
	best, lag := 0.0, 0
	n := float64(t.count)
	for i, m := range t.moments {
		xx, yy := n*m.xx-m.x*m.x, n*m.yy-m.y*m.y
		if xx <= 0 || yy <= 0 {
			continue
		}
		c := (n*m.xy - m.x*m.y) / math.Sqrt(xx*yy)
		if c > best {
			best, lag = c, lagRange-i
		}
	}
	return lag * 10, int(math.Round(min(1, best) * 100))
}
