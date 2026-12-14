package assistant

import (
	"context"
	"os"
	"testing"
	"time"

	"quasarbridge/internal/playerlink"
)

func TestOrionPairedFeed(t *testing.T) {
	if os.Getenv("ORION_FEED_TEST") != "1" {
		t.Skip("requires explicit access to paired YouTube feed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 33*time.Second)
	defer cancel()
	if playerlink.FeedGeneration() == "" {
		t.Fatal("no account helper")
	}
	l := youtubeLibrary{}
	begin := time.Now()
	b, e := l.report(ctx, "all")
	if e != nil {
		t.Fatal(e)
	}
	fresh := time.Since(begin)
	data := l.both.data
	if !b.Bell || len(data.Home) == 0 || len(b.Items) == 0 {
		t.Fatal("missing home or bell")
	}
	marked := 0
	for _, c := range data.Home {
		if c.Progress >= 0 {
			marked++
		}
	}
	id, e := l.selectID("включи первое", "@1")
	if e != nil || id == "" || id != l.ids[0] {
		t.Fatal("invalid selection")
	}
	if _, err := l.selectID("включи номер 99", "@99"); err == nil {
		t.Fatal("invalid choice accepted")
	}
	previous := l.both.at
	begin = time.Now()
	again, e := l.report(ctx, "all")
	if e != nil || l.both.at != previous || len(again.Items) != len(b.Items) || id != l.ids[0] {
		t.Fatal("lost cache")
	}
	t.Logf("home=%d bell=%d marked=%d choices=%d read=%v repeat=%v", len(data.Home), len(data.Bell), marked, len(b.Items), fresh, time.Since(begin))
}
