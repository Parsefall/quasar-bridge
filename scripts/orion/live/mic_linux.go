package main

import (
	"context"
	"encoding/binary"
	"io"
	"os/exec"
)

// Orion shares a PDM source with the 96 kHz wake-word loopback. Keep the
// hardware rate unchanged. The echo canceller expects a 48 kHz front end.
func micRecorder(ctx context.Context) *exec.Cmd {
	return start(ctx, "/usr/bin/arecord", "-q", "-D", "hw:0,1", "-t", "raw", "-f", "S16_LE", "-r", "96000", "-c", "8", "--period-size=960", "--buffer-size=9600")
}

type micReader struct {
	in   [rawSize * 2]byte
	prev [channels][2]int32
}

func (m *micReader) read(r io.Reader, dst *[rawSize]byte) error {
	if _, err := io.ReadFull(r, m.in[:]); err != nil {
		return err
	}
	// 4-tap binomial low pass before decimation. Preserve the final pair per
	// channel so adjacent 10 ms chunks don't introduce a join discontinuity.
	for i := 0; i < samples*3; i++ {
		for ch := 0; ch < channels; ch++ {
			k := (i*2*channels + ch) * 2
			a := int32(int16(binary.LittleEndian.Uint16(m.in[k:])))
			b := int32(int16(binary.LittleEndian.Uint16(m.in[k+channels*2:])))
			last := m.prev[ch]
			y := (last[0] + 3*last[1] + 3*a + b) / 8
			binary.LittleEndian.PutUint16(dst[2*(i*channels+ch):], uint16(int16(y)))
			m.prev[ch] = [2]int32{a, b}
		}
	}
	return nil
}
