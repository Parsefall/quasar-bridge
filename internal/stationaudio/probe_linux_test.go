package stationaudio

import (
	"context"
	"github.com/hajimehoshi/go-mp3"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Optional integration check. Never opens ALSA or a microphone.
func TestOrionPublicAudio(t *testing.T) {
	if os.Getenv("ORION_PUBLIC_AUDIO_TEST") != "1" {
		t.Skip("requires public Audius network access")
	}
	c, stop := context.WithTimeout(t.Context(), 70*time.Second)
	defer stop()
	start := time.Now()
	q, e := Audius(c, "piano")
	if e != nil {
		t.Fatal(e)
	}
	t.Log("search ms", time.Since(start).Milliseconds(), "tracks", len(q.list))
	for _, action := range []string{"play", "resume", "next", "previous"} {
		if action == "resume" {
			q = q.Bookmark()
		} else if action != "play" && !q.Command(action) {
			t.Fatal(action)
		}
		started := time.Now()
		_, initial := q.Current()
		err := q.Stream(c, func(src io.Reader) error {
			d, e := mp3.NewDecoder(src)
			if e != nil {
				return e
			}
			pcm := make([]byte, 8192)
			n, nz, pss := 0, 0, 0
			first := time.Since(started).Milliseconds()
			for n < d.SampleRate()*4*4 {
				r, e := d.Read(pcm)
				n += r
				for _, v := range pcm[:r] {
					if v != 0 {
						nz++
					}
				}
				if e != nil {
					return e
				}
				if n%16384 < r {
					b, _ := os.ReadFile("/proc/self/smaps_rollup")
					for _, s := range strings.Split(string(b), "\n") {
						if strings.HasPrefix(s, "Pss:") {
							v, _ := strconv.Atoi(strings.Fields(s)[1])
							pss = max(pss, v)
						}
					}
				}
			}
			t.Log(action, "offset", int(initial*1000), "first ms", first, "sample rate", d.SampleRate(), "nonzero", nz > 1000, "PSS KiB", pss)
			return nil
		})
		if err != nil {
			t.Fatal(action, err)
		}
	}
}
