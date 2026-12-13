package main

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestSwitch(t *testing.T) {
	const on = " gpio-437 (GPIOC_10            |mute-switch         ) in  hi ACTIVE LOW"
	if !enabled(on) {
		t.Fatal("switch")
	}
	for _, bad := range []string{"", on + "\n" + on, " gpio-437 (GPIOC_10 |mute-switch ) in lo ACTIVE LOW", " gpio-437 (GPIOC_10 |mute-key ) in hi", " gpio-410 (GPIOC_10 |mute-switch ) in hi", " gpio-437 (GPIOC_10 |mute-switch ) out hi"} {
		if enabled(bad) {
			t.Fatal("allowed unknown/muted switch")
		}
	}
	if transmitting("block") || transmitting("") || !transmitting("listen\n") {
		t.Fatal("gate")
	}
}

func TestMicFormat(t *testing.T) {
	p := newProcessor()
	var raw [rawSize]byte
	for i := range samples * 3 {
		v := int16(700 * math.Sin(float64(i)*2*math.Pi*1000/48000))
		binary.LittleEndian.PutUint16(raw[(i*channels+4)*2:], uint16(v))
	}
	out, v := p.frame(&raw)
	if v < 450 || v > 520 || p.selected != 4 || len(out) != 320 {
		t.Fatal(v, p.selected)
	}
	peak, n, prev := 0, 0, 0
	for i := 0; i < len(out); i += 2 {
		x := int(int16(binary.LittleEndian.Uint16(out[i:])))
		if x > peak {
			peak = x
		}
		if prev < 0 && x >= 0 {
			n++
		}
		prev = x
	}
	if peak < 3300 || peak > 5500 || n < 8 || n > 11 {
		t.Fatal(peak, n)
	}
	p.clear()
	clear(raw[:])
	out, v = p.frame(&raw)
	if v != 0 || out != [320]byte{} {
		t.Fatal("audio leaked across gate")
	}
}
func TestRecoverDeadChannel(t *testing.T) {
	p := newProcessor()
	for range 20 {
		p.choose([channels]float64{655, 655, 80, 80})
	}
	if p.selected != 0 {
		t.Fatal("fixture did not start on channel 0")
	}
	for range 10 {
		p.choose([channels]float64{0, 0, 85, 85, 65, 65, 50, 50})
	}
	if p.selected != 2 {
		t.Fatalf("stuck on channel %d", p.selected)
	}
	for range 500 {
		p.choose([channels]float64{0, 0, 24, 24, 865, 865})
	}
	if p.selected != 2 {
		t.Fatal("healthy channel changed during speech")
	}
}
func TestIgnoreStartupClick(t *testing.T) {
	p := newProcessor()
	p.choose([channels]float64{18000, 0, 0, 0})
	for range 5 {
		p.choose([channels]float64{0, 0, 120, 120})
	}
	if p.selected != 2 {
		t.Fatal("latched on initial transient")
	}
}
func TestSaturation(t *testing.T) {
	var raw [rawSize]byte
	for i := range samples * 3 {
		if i%48 < 24 {
			binary.LittleEndian.PutUint16(raw[i*channels*2:], 32767)
		} else {
			binary.LittleEndian.PutUint16(raw[i*channels*2:], 32768)
		}
	}
	p := newProcessor()
	out, _ := p.frame(&raw)
	for i := 0; i < len(out); i += 2 {
		if math.Abs(float64(int16(binary.LittleEndian.Uint16(out[i:])))) > 26001 {
			t.Fatal("clipping")
		}
	}
}
