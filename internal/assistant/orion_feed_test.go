package assistant

import (
	"context"
	"encoding/json"
	"quasarbridge/internal/playerlink"
	"quasarbridge/internal/sound"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestOrionDigestScope(t *testing.T) {
	for s, expect := range map[string]string{
		"Алиса, что нового вышло на ютубе?":            "all",
		"что в колокольчике ютуба":                     "bell",
		"какие у меня рекомендации на ютубе":           "home",
		"покажи уведомления и рекомендации на YouTube": "all",
		"как отключить уведомления на ютубе":           "",
		"что нового в мире":                            "", "включи кубок мц на ютубе": "",
		"не показывай уведомления на ютубе": "",
	} {
		if x := feedScope(s); x != expect {
			t.Errorf("%s => %q", s, x)
		}
	}
	cfg := mediaConfig()
	cfg.AllowedTools = []string{"youtube_digest", "play_youtube", "get_station_state"}
	tools := &Tools{Config: Config{MCPServers: []MCPServerConfig{cfg}}}
	ctx := sound.WithPlayer(sound.WithMediaInput(t.Context(), "что нового на ютубе"), func(context.Context, sound.Request) error { t.Fatal("unexpected action"); return nil })
	set, close := tools.ForRequest(ctx)
	defer close()
	r := set.(*mcpRequestTools)
	if defs := r.Definitions(); len(defs) != 1 || defs[0].Function.Name != mcpAlias("media", "youtube_digest") {
		t.Fatal("digest permits unrelated tools")
	}
	calls := r.InitialCallsForConversation(nil)
	if len(calls) != 1 || calls[0].Name != mcpAlias("media", "youtube_digest") {
		t.Fatal(calls)
	}
	if _, e := r.Call(ctx, mcpAlias("media", "play_youtube"), `{"query":"foo"}`); e == nil {
		t.Fatal("title must not trigger actions")
	}
	if _, e := feedRequest(sound.SimulateMedia(ctx), "что нового на ютубе"); e == nil {
		t.Fatal("diagnostics cannot read feed")
	}
}
func TestOrionFeedDeduplicateAndProgress(t *testing.T) {
	f := playerlink.Feed{BellOK: true, Home: []playerlink.Card{
		{Video: "aaaaaaaaaaa", Title: "Duplicate", Kind: "home", Progress: 99},
		{Video: "bbbbbbbbbbb", Title: "Home", Kind: "home", Progress: -1},
	}, Bell: []playerlink.Card{
		{Video: "aaaaaaaaaaa", Title: "Old", Kind: "upload", Channel: "One", Progress: -1},
		{Video: "ccccccccccc", Title: "New", Kind: "upload", Channel: "One", Progress: -1},
	}}
	b, ids := summarize(f, "all", "")
	if len(b.Items) != 3 || ids[0] != "ccccccccccc" || ids[2] != "aaaaaaaaaaa" || b.Items[2].Watch != "almost_complete" || b.Items[1].Watch != "unknown" || b.Items[1].Number != 2 {
		t.Fatal(b, ids)
	}
	b, _ = summarize(f, "home", "")
	if b.Bell || len(b.Items) != 2 {
		t.Fatal(b)
	}
}

func TestOrionSpokenYouTubeChoice(t *testing.T) {
	for s, n := range map[string]int{"Алиса, включи первое": 1, "давай второй ролик": 2, "поставь видео номер три из сводки": 3, "включи четвёртое": 4, "включи номер 12": 12, "шестое": 6, "включи первый раунд": 0, "не включай первое": 0, "под номером пять": 5, "включи второй трек в вк": 0, "что в пятом видео": 0} {
		if got := spokenChoice(s); got != n {
			t.Errorf("%s => %d", s, got)
		}
	}
}
func TestOrionDigestFitsMCP(t *testing.T) {
	f := playerlink.Feed{}
	for i := range 30 {
		f.Home = append(f.Home, playerlink.Card{Video: string(rune(65 + i)), Kind: "home", Title: strings.Repeat("\"", 140), Channel: strings.Repeat("ж", 80), Age: strings.Repeat("а", 48)})
	}
	b, ids := summarize(f, "home", "")
	raw, _ := json.Marshal(b)
	payload, _ := json.Marshal(map[string]any{"content": []string{string(raw)}})
	if len(ids) < 5 || len(ids) != len(b.Items) || utf8.RuneCount(payload) > 12000 {
		t.Fatal("invalid digest size", len(ids), utf8.RuneCount(payload))
	}
}
