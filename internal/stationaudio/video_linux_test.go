package stationaudio

import (
	"context"
	"github.com/hajimehoshi/go-mp3"
	"io"
	"os"
	"testing"
	"time"
)

func TestOrionPublicVideo(t *testing.T) {
	if os.Getenv("ORION_PUBLIC_VIDEO_TEST") != "1" {
		t.Skip("requires isolated Linux worker and network")
	}
	c, stop := context.WithTimeout(t.Context(), 70*time.Second)
	defer stop()
	start := time.Now()
	q, e := YouTube(c, "Big Buck Bunny Blender Foundation")
	if e != nil {
		t.Fatal("resolve", e)
	}
	t.Log("search ms", time.Since(start).Milliseconds(), "tracks", len(q.list), "kind", q.meta.Kind)
	for _, action := range []string{"play", "resume", "seek"} {
		if action == "resume" {
			q = q.Bookmark()
		} else if action == "seek" {
			if s := q.Seek(c, "вперед на десять секунд"); s != "moved" {
				t.Fatal(s)
			}
		}
		started := time.Now()
		_, initial := q.Current()
		err := q.Stream(c, func(src io.Reader) error {
			d, e := mp3.NewDecoder(src)
			if e != nil {
				return e
			}
			pcm := make([]byte, 8192)
			n, nz := 0, 0
			first := time.Since(started).Milliseconds()
			for n < d.SampleRate()*4*5 {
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
			}
			t.Log(action, "offset", int(initial*1000), "first ms", first, "sample rate", d.SampleRate(), "nonzero", nz > 1000)
			if nz == 0 {
				t.Error("empty signal")
			}
			return nil
		})
		if err != nil {
			t.Fatal(action, err)
		}
	}
}
