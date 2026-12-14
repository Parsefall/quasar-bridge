package stationaudio

import (
	"encoding/json"
	"testing"
)

func TestOrionVideoMetadata(t *testing.T) {
	var v video
	err := json.Unmarshal([]byte(`{"id":"0123456789A","duration":180,"marks":[[0,"Заставка"],[11.5,"Раунд 1"]],"skips":[[0,6],[6,11.5]]}`), &v)
	if err != nil || len(v.Marks) != 2 || v.Marks[1].Title != "Раунд 1" || v.after(0) != 11.5 || v.after(12) != 12 {
		t.Fatal(err, v.Marks)
	}
	q := newQueue([]Track{v.track()}, nil)
	q.video = true
	q.meta = &v
	if q.Chapter() != "Заставка" {
		t.Fatal(q.Chapter())
	}
	q.jump(15)
	saved := q.Bookmark()
	if !saved.Video() || saved.Chapter() != "Раунд 1" || saved.current().ID != v.ID {
		t.Fatal("lost queue")
	}
	if !q.Command("restart") || saved.Chapter() != "Раунд 1" {
		t.Fatal("changed saved position")
	}
	for _, s := range []string{"http://test.googlevideo.com/videoplayback", "https://user@test.googlevideo.com/videoplayback", "https://example.com/videoplayback", "https://127.0.0.1/", "https://test.googlevideo.com:123/videoplayback", "https://test.googlevideo.com/other"} {
		if validStream(s) {
			t.Fatal("bad stream accepted")
		}
	}
	if !validStream("https://test.googlevideo.com/videoplayback?x=1") {
		t.Fatal("cdn")
	}
}
