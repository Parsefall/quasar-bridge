package main

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"testing"
	"time"
)

func TestCaptureDelay(t *testing.T) {
	var d captureDelay
	for i := 1; i <= 40; i++ {
		var in, want block
		in[0], in[len(in)-1] = byte(i), byte(100+i)
		if i > 3 {
			want[0], want[len(want)-1] = byte(i-3), byte(100+i-3)
		}
		if got := d.push(in); got != want {
			t.Fatalf("misaligned mic at block %d", i)
		}
	}
}

// Hardware-free playback and capture. Feed two synthetic S16_LE 16 kHz
// fixtures through the installed Speex worker, without opening audio devices.
func TestSyntheticOverlapTiming(t *testing.T) {
	far, near := os.Getenv("ORION_TEST_PLAYBACK"), os.Getenv("ORION_TEST_INTERRUPT")
	if far == "" || near == "" {
		t.Skip("requires two synthetic speech files and the echo worker")
	}
	read := func(path string) []float64 {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil || len(data) < 16000 || len(data) > 320000 || len(data)%2 != 0 {
			t.Fatal("invalid fixture")
		}
		v := make([]float64, len(data)/2)
		for i := range v {
			v[i] = float64(int16(binary.LittleEndian.Uint16(data[i*2:])))
		}
		return v
	}
	x, y := read(far), read(near)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	a := &echoPipe{worker: start(ctx, root+"/bin/orion-aec")}
	var err error
	if a.input, err = a.worker.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if a.output, err = a.worker.StdoutPipe(); err != nil {
		t.Fatal(err)
	}
	if err = a.worker.Start(); err != nil {
		t.Fatal(err)
	}
	defer stop(a.worker)
	defer a.input.Close()
	const startNear = 700
	var early, late float64
	var out []float64
	for i := 0; i < startNear+len(y)/samples+10; i++ {
		var input, reference block
		for j := range samples {
			k := i*samples + j
			// The digital reference reaches the original reader 20 ms late.
			mic := 0.30 * x[k%len(x)]
			if k >= startNear*samples && k-startNear*samples < len(y) {
				mic += 0.35 * y[k-startNear*samples]
			}
			binary.LittleEndian.PutUint16(input[2*j:], uint16(int16(mic)))
			if k >= 2*samples {
				binary.LittleEndian.PutUint16(reference[2*j:], uint16(int16(x[(k-2*samples)%len(x)])))
			}
		}
		a.written = time.Now()
		a.total = int64(i + 5)
		a.ring[i%len(a.ring)] = reference
		b, e := a.process(input, true)
		if e != nil {
			t.Fatal(e)
		}
		if i >= 250 && i < startNear {
			v, w := blockRMS(&input), blockRMS(&b)
			early += v * v
			late += w * w
		}
		if i >= startNear {
			for j := range samples {
				out = append(out, float64(int16(binary.LittleEndian.Uint16(b[2*j:]))))
			}
		}
	}
	db := 10 * math.Log10(early/max(1, late))
	var best float64
	for lag := 3 * samples; lag <= 6*samples; lag += samples {
		var xy, xx, yy float64
		for i, v := range y {
			w := out[i+lag]
			xx += v * v
			yy += w * w
			xy += v * w
		}
		best = max(best, xy/math.Sqrt(max(1, xx*yy)))
	}
	lag, corr := a.timing.estimate()
	t.Logf("reference lead %d ms, correlation %d%%, suppression %.1f dB, near speech correlation %.3f", lag, corr, db, best)
	if lag != 10 || corr < 65 || !(db > 10 && best > 0.65) {
		t.Fatal("failed alignment or lost near speech")
	}
}

func TestEchoTiming(t *testing.T) {
	var before, after, silent echoTiming
	var d captureDelay
	var history [3]block
	for i := 0; i < 500; i++ {
		// Recreate a reference arriving two frames later than the echo.
		var b block
		amp := uint16((i*i*31 + 17*i) % 5500)
		for k := range samples {
			binary.LittleEndian.PutUint16(b[2*k:], amp)
		}
		history[i%3] = b
		ref := history[(i+1)%3]
		before.add(b, ref)
		after.add(d.push(b), ref)
		silent.add(b, block{})
	}
	for _, tc := range []struct {
		name            string
		timing          *echoTiming
		lag, confidence int
	}{
		{"late", &before, -20, 100}, {"aligned", &after, 10, 100}, {"silent", &silent, 0, 0},
	} {
		if lag, c := tc.timing.estimate(); lag != tc.lag || c != tc.confidence {
			t.Errorf("%s: lag=%d correlation=%d", tc.name, lag, c)
		}
	}
}
