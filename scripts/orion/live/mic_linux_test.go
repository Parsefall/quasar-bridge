package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func TestOrionInputRate(t *testing.T) {
	c := micRecorder(t.Context())
	if !bytes.Contains([]byte(c.String()), []byte("-r 96000 -c 8")) {
		t.Fatal("incorrect device clock")
	}
	var data [rawSize * 2]byte
	for i := range samples * 6 {
		v := int16(700 * math.Sin(float64(i)*2*math.Pi*1000/96000))
		binary.LittleEndian.PutUint16(data[(i*channels+4)*2:], uint16(v))
	}
	var source micReader
	var raw [rawSize]byte
	p := newProcessor()
	for range 4 {
		if err := source.read(bytes.NewReader(data[:]), &raw); err != nil {
			t.Fatal(err)
		}
		out, level := p.frame(&raw)
		if p.selected != 4 || level < 460 || level > 520 {
			t.Fatal("lost 96 kHz input")
		}
		n := 0
		for i := 2; i < len(out); i += 2 {
			if int16(binary.LittleEndian.Uint16(out[i-2:])) < 0 && int16(binary.LittleEndian.Uint16(out[i:])) >= 0 {
				n++
			}
		}
		if n < 9 || n > 11 {
			t.Fatalf("pitch changed %d", n)
		}
	}
	if source.read(bytes.NewReader(data[:len(data)-1]), &raw) == nil {
		t.Fatal("incomplete frame accepted")
	}
}
