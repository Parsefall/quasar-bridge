package main

import (
	"encoding/binary"
	"math"
	"strings"
)

const (
	channels = 8
	samples  = 160 // native Alisa Voice datagram, 10 ms at 16 kHz mono
	rawSize  = samples * channels * 2 * 3
)

func enabled(gpio string) bool {
	matches := 0
	for _, line := range strings.Split(gpio, "\n") {
		if !strings.Contains(line, "|mute-switch ") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 3 || f[0] != "gpio-437" || !strings.Contains(line, "GPIOC_10") {
			return false
		}
		on := false
		for i, s := range f {
			if s == "in" && i+1 < len(f) && f[i+1] == "hi" {
				on = true
			}
		}
		if !on {
			return false
		}
		matches++
	}
	return matches == 1
}

func transmitting(flag string) bool {
	return strings.TrimSpace(flag) == "listen"
}

type processor struct {
	selected int
	primed   bool
	weak     int
	changes  int
	power    [channels]float64
	delay    [21]float64
	coefs    [21]float64
	dc, gain float64
	max      [channels]float64
}

// Ignore one-frame peaks on startup. Once a channel is working, keep it
// stable for echo cancellation unless it drops out while another is live.
func (p *processor) choose(levels [channels]float64) {
	best := 0
	for i, v := range levels {
		p.power[i] = .8*p.power[i] + .2*math.Min(v, 32)
		if p.power[i] > p.power[best] {
			best = i
		}
	}
	if p.primed {
		if levels[p.selected] >= 1 && (levels[p.selected] >= 4 || p.power[best] < 16) {
			p.weak = 0
			return
		}
		p.weak++
		if p.weak < 8 {
			return
		}
		p.primed = false
		p.power[p.selected] = 0
	}
	if best != p.selected && levels[best] >= 1 {
		p.clear()
		p.gain = 6
		p.selected = best
		p.changes++
	}
	p.primed = p.power[p.selected] >= 8 && levels[p.selected] >= 1
	p.weak = 0
}

func newProcessor() *processor {
	p := &processor{gain: 6}
	// Windowed sinc, 6.4 kHz cutoff, decimate from 48 to 16 kHz.
	sum := 0.0
	for i := range p.coefs {
		x := float64(i - 10)
		f := 6400.0 / 48000
		k := 2 * f
		if x != 0 {
			k = math.Sin(2*math.Pi*f*x) / (math.Pi * x)
		}
		p.coefs[i] = k * (.54 + .46*math.Cos(math.Pi*x/10))
		sum += p.coefs[i]
	}
	for i := range p.coefs {
		p.coefs[i] /= sum
	}
	return p
}

func (p *processor) clear() {
	clear(p.delay[:])
	p.dc = 0
}

func (p *processor) frame(raw *[rawSize]byte) (out [samples * 2]byte, level float64) {
	var energy, mean [channels]float64
	for i := 0; i < len(raw); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(raw[i : i+2])))
		ch := (i / 2) % channels
		energy[ch] += v * v
		mean[ch] += v
	}
	for i := range energy {
		mean[i] /= samples * 3
		energy[i] = math.Sqrt(math.Max(0, energy[i]/(samples*3)-mean[i]*mean[i]))
		p.max[i] = math.Max(p.max[i], energy[i])
	}
	p.choose(energy)
	level = energy[p.selected]
	var block [samples]float64
	peak := 1.0
	for i := range samples {
		copy(p.delay[:], p.delay[3:])
		for j := range 3 {
			off := 2 * ((i*3+j)*channels + p.selected)
			v := float64(int16(binary.LittleEndian.Uint16(raw[off : off+2])))
			p.dc += .012 * (v - p.dc)
			p.delay[len(p.delay)-3+j] = v - p.dc
		}
		for k, w := range p.coefs {
			block[i] += p.delay[k] * w
		}
		peak = math.Max(peak, math.Abs(block[i]))
	}
	target := math.Min(16, 26000/peak)
	if p.gain > target {
		p.gain = target
	} else {
		p.gain += .02 * (target - p.gain)
	}
	for i, v := range block {
		binary.LittleEndian.PutUint16(out[2*i:], uint16(int16(math.Round(v*p.gain))))
	}
	return
}
