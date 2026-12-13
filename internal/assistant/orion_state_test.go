package assistant

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"

	"quasarbridge/internal/llm"
	"quasarbridge/internal/playerlink"
	"quasarbridge/internal/reply"
	"quasarbridge/internal/sound"
)

func TestOrionControlLanguage(t *testing.T) {
	for s, want := range map[string]string{
		"Алиса, на паузу!": "pause", "Алиса, поставь на паузу": "pause", "пауза": "pause", "поставь трек на паузу": "pause",
		"Алиса, продолжи": "resume", "продолжай": "resume", "сними с паузы": "resume", "стоп": "stop", "дальше": "next",
		"Алиса, что за трек сейчас играет?": "info", "Что сейчас играет": "info", "Что за песня": "info",
		"Кто поёт?": "info", "Как называется этот трек?": "info", "Что на паузе": "info", "Подскажи, что за видео?": "info",
		"Почему сейчас играет радио": "", "продолжи рассказ": "", "не ставь на паузу": "", "на паузу и включи песню": "", "что это": "", "Алиса, что?": "", "кто поёт эту песню в фильме": "", "дальше расскажи про космос": "",
	} {
		if got := transportAction(s); got != want {
			t.Errorf("%q => %q want %q", s, got, want)
		}
	}
	if !requestedControl("можешь поставить на паузу", "pause") || requestedControl("не ставь на паузу", "pause") || requestedControl("можешь поставить на паузу", "resume") || requestedControl("что за трек", "stop") {
		t.Fatal("intent guard")
	}
}

func TestOrionBookmark(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	m := mediaStreams{current: &streamTicket{active: true, pc: a}}
	defer m.closeLocked()
	var output []sound.Request
	ctx := sound.WithPlayer(t.Context(), func(_ context.Context, r sound.Request) error { output = append(output, r); return nil })
	fail := func(context.Context) playerlink.State { return playerlink.State{Status: "timeout"} }
	if _, ok := m.control(ctx, "pause", fail); !ok || m.current == nil || len(output) != 0 {
		t.Fatal("missing position must not fall through to native music")
	}
	state := playerlink.State{Video: "a1234567_XY", Status: "playing", Position: 124.25, Duration: 501, Title: "title https://example.com <tag>", Chapter: "round 2", Channel: "channel"}
	if _, ok := m.control(ctx, "pause", func(context.Context) playerlink.State { return state }); !ok || m.current != nil || m.paused == nil || m.paused.state != state || len(output) != 1 || output[0].Command != "stop" {
		t.Fatal(output)
	}
	for _, a := range []string{"pause", "info", "next", "previous"} {
		if _, ok := m.control(ctx, a, fail); !ok {
			t.Fatal(a)
		}
	}
	p := m.snapshot(ctx)
	if p.Status != "paused" || p.Source != "youtube" || p.Position == nil || *p.Position != 124.25 || !strings.Contains(p.spoken(), "round 2") || strings.ContainsAny(p.spoken(), "<>/") || len(output) != 1 {
		t.Fatal(p)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, ok := m.control(cancelled, "resume", fail); !ok || m.paused == nil || len(output) != 1 {
		t.Fatal("lost bookmark on failed resume")
	}
	if _, ok := m.control(ctx, "stop", fail); !ok || m.paused != nil {
		t.Fatal("stale bookmark")
	}
	if _, ok := m.control(ctx, "resume", fail); ok {
		t.Fatal("native source blocked")
	}
}

func TestOrionICY(t *testing.T) {
	var titles []string
	r, e := newRadioReader(strings.NewReader("abc\x01StreamTitle='X';def\x00ghi\x01StreamTitle='';\x00"), "3", func(s string) { titles = append(titles, s) })
	if e != nil {
		t.Fatal(e)
	}
	b, err := io.ReadAll(r)
	if err != nil || string(b) != "abcdefghi" || len(titles) != 2 || titles[0] != "X" || titles[1] != "" {
		t.Fatal(string(b), err, titles)
	}
	if _, e := newRadioReader(nil, "0", nil); e == nil {
		t.Fatal("unsafe interval")
	}
}

type stateChat struct{ seen string }

func (c *stateChat) Chat(ctx context.Context, m []llm.Message, _ []llm.Tool) (llm.Message, error) {
	for _, msg := range m {
		if msg.Role == "tool" {
			c.seen += msg.Content
		}
	}
	return llm.Message{Role: "assistant", Content: "Проверила."}, nil
}

func TestOrionStationMCP(t *testing.T) {
	StopMedia()
	defer StopMedia()
	cfg := mediaConfig()
	cfg.AllowedTools = []string{"get_station_state", "control_playback"}
	tools := &Tools{Config: Config{MCPServers: []MCPServerConfig{cfg}}}
	var requests []sound.Request
	ctx := sound.WithPlayer(t.Context(), func(_ context.Context, r sound.Request) error { requests = append(requests, r); return nil })
	ctx = sound.WithPlaybackState(ctx, sound.PlaybackState{Present: true, Device: sound.DeviceInfo{Volume: new(uint32(4)), SoundMuted: new(false)}, StreamID: "private", Title: "Native", PlayerState: "Playing"})
	fake := &stateChat{}
	agent := &Agent{Client: fake, Tools: tools, MaxCalls: 4, MaxRounds: 2}
	if _, err := agent.Complete(sound.WithMediaInput(ctx, "расскажи об этом треке"), []llm.Message{{Role: "user", Content: "расскажи об этом треке"}}, false); err != nil || !strings.Contains(fake.seen, "Native") || !strings.Contains(fake.seen, "volume") || !strings.Contains(fake.seen, "sound_muted") || strings.Contains(fake.seen, "private") {
		t.Fatal(fake.seen, err)
	}
	if err := localStreams.start(ctx, &radioCatalog[0], ""); err != nil {
		t.Fatal(err)
	}
	call := func(ctx context.Context, name, args string) (any, error) {
		s, close := tools.ForRequest(ctx)
		defer close()
		return s.Call(ctx, mcpAlias("media", name), args)
	}
	if _, err := call(ctx, "get_station_state", "{}"); err == nil {
		t.Fatal("text client obtained state")
	}
	ctx = sound.WithMediaInput(ctx, "можешь поставить на паузу")
	if _, err := call(sound.SimulateMedia(ctx), "get_station_state", "{}"); err == nil {
		t.Fatal("simulation obtained state")
	}
	if _, err := call(ctx, "control_playback", `{"action":"stop"}`); err == nil {
		t.Fatal("wrong verb authorized")
	}
	result, err := call(ctx, "control_playback", `{"action":"pause"}`)
	if err != nil || len(requests) != 2 || requests[1].Command != "stop" {
		t.Fatal(result, err)
	}
	v, err := call(ctx, "get_station_state", "{}")
	if err != nil || !strings.Contains(fmt.Sprint(v), "paused") || !strings.Contains(fmt.Sprint(v), "Наше Радио") {
		t.Fatal(v, err)
	}
	if _, ok := MediaCommand(ctx, "продолжи"); !ok || len(requests) != 3 || requests[2].Title != radioCatalog[0].Name || requests[2].URL == requests[0].URL {
		t.Fatal(requests)
	}
}

func TestOrionShortcutCancelDuringPause(t *testing.T) {
	pc, relay := net.Pipe()
	defer relay.Close()
	m := mediaStreams{current: &streamTicket{active: true, pc: pc}}
	defer m.closeLocked()
	ctx, cancel := context.WithCancel(sound.WithShortcut(t.Context()))
	defer cancel()
	state := playerlink.State{Status: "playing", Video: "A9b_12-c3De", Position: 187, Duration: 500}
	answer, ok := m.control(ctx, "pause", func(query context.Context) playerlink.State {
		cancel() // firmware paused and cancelled TextInput during the round trip
		if query.Err() != nil {
			t.Fatal("bookmark request cancelled by firmware")
		}
		return state
	})
	if !ok || answer != "Пауза." || m.current != nil || m.paused == nil || m.paused.state != state {
		t.Fatal(answer, m.paused)
	}
	m.current = &streamTicket{station: &radioCatalog[0]}
	m.paused = nil
	var req sound.Request
	resume := sound.WithPlayer(sound.WithPlaybackState(t.Context(), sound.PlaybackState{Present: true, PlayerState: "Paused"}), func(_ context.Context, r sound.Request) error { req = r; return nil })
	answer, ok = m.control(resume, "resume", nil)
	if !ok || answer != "Продолжаю." || req.Title != radioCatalog[0].Name || req.URL == "" {
		t.Fatal("open stream misreported as audible", answer)
	}
}

func TestOrionClosePausedVideo(t *testing.T) {
	if transportAction("Алиса, закрой ютуб") != "close_youtube" || !requestedControl("всё я досмотрел можешь закрывать", "close_youtube") || requestedControl("не закрывай ютуб", "close_youtube") || requestedControl("на паузу", "close_youtube") {
		t.Fatal("close intent")
	}
	for _, action := range []string{"stop", "close_youtube"} {
		called := ""
		m := mediaStreams{closePaused: func(video string) error { called = video; return nil }, paused: &bookmark{state: playerlink.State{Video: "A9b_12-c3De", Status: "playing", Position: 100, Duration: 300}}}
		_, ok := m.control(t.Context(), action, nil)
		if !ok || called != "A9b_12-c3De" || m.paused != nil {
			t.Fatal(action, called)
		}
		m.paused = &bookmark{station: &radioCatalog[0]}
		m.control(t.Context(), "close_youtube", nil)
		if m.paused == nil {
			t.Fatal("closed radio")
		}
	}
}

func TestOrionVKBookmarkAndAlarmPriority(t *testing.T) {
	StopMedia()
	defer StopMedia()
	b := &bookmark{state: playerlink.State{VK: "private search", Title: "Track name", Video: "123456789ab", Status: "playing", Position: 17, Duration: 235}}
	localStreams.mu.Lock()
	localStreams.paused = b
	localStreams.mu.Unlock()
	ctx := sound.WithPlayer(t.Context(), func(context.Context, sound.Request) error { t.Fatal("unwanted playback"); return nil })
	p := localStreams.snapshot(ctx)
	if p.Source != "vk_music" || p.Status != "paused" || !strings.Contains(p.spoken(), "Track name") || strings.Contains(p.spoken(), "private") {
		t.Fatal(p)
	}
	if _, ok := MediaCommand(ctx, "закрой ютуб"); !ok || localStreams.paused != b {
		t.Fatal("close_youtube affected VK")
	}
	ctx = sound.WithPlaybackState(ctx, sound.PlaybackState{Device: sound.DeviceInfo{AlarmRinging: new(true)}})
	if _, ok := MediaCommand(ctx, "стоп"); ok || localStreams.paused != b {
		t.Fatal("ringing alarm must take priority over music")
	}
	localStreams.mu.Lock()
	localStreams.paused = nil
	localStreams.mu.Unlock()
}

func TestOrionStationTransport(t *testing.T) {
	for s, want := range map[string]string{"Алиса, назад!": "previous", "переключи трек": "next", "пропусти": "next", "следующая станция": "next", "перемешай": "shuffle", "отключи повтор": "normal", "включи повтор": "repeat", "продолжи вк музыку": "resume", "закрой вк": "close_vk", "перемотай на минуту назад": "", "включи альбом сначала группы Кино": ""} {
		if got := transportAction(s); got != want {
			t.Errorf("%s => %s, expected %s", s, got, want)
		}
	}
	m := &mediaStreams{current: &streamTicket{active: true, station: &radioCatalog[0]}}
	defer m.closeLocked()
	var output sound.Request
	ctx := sound.WithPlayer(t.Context(), func(_ context.Context, r sound.Request) error { output = r; return nil })
	for _, step := range []struct {
		action string
		index  int
	}{{"previous", len(radioCatalog) - 1}, {"next", 0}, {"next", 1}} {
		if _, ok := m.control(ctx, step.action, nil); !ok || output.Title != radioCatalog[step.index].Name {
			t.Fatal(step.action, output.Title)
		}
	}
}

func TestOrionExternalEndGuardsAgainstAutoNext(t *testing.T) {
	StopMedia()
	defer StopMedia()
	ticket := &streamTicket{active: true}
	localStreams.mu.Lock()
	localStreams.current = ticket
	localStreams.mu.Unlock()
	if !OwnsPlayback() {
		t.Fatal("unprotected active stream")
	}
	localStreams.retire(ticket)
	if !OwnsPlayback() {
		t.Fatal("unprotected stream end")
	}
	StopMedia()
	if OwnsPlayback() {
		t.Fatal("explicit native handoff still blocked")
	}
}

func TestOrionPlayerAckScope(t *testing.T) {
	ctx := reply.WithPolicy(t.Context())
	text, ok := playerMoved(sound.WithShortcut(context.WithoutCancel(ctx)))
	if !ok || text == "" || !reply.PlayerAck(ctx) || reply.PlayerAck(reply.WithPolicy(ctx)) {
		t.Fatal("acknowledgment not scoped to one speaker request")
	}
}

func TestOrionResumeAliases(t *testing.T) {
	StopMedia()
	defer StopMedia()
	for _, word := range []string{"продолжи", "продолжай", "играй", "плей", "play"} {
		for _, shortcut := range []bool{false, true} {
			text := "Алиса, " + word + "!"
			var requests []sound.Request
			ctx := sound.WithPlayer(t.Context(), func(_ context.Context, r sound.Request) error { requests = append(requests, r); return nil })
			if shortcut {
				text = word
				ctx = sound.WithShortcut(ctx)
			}
			localStreams.mu.Lock()
			localStreams.paused = &bookmark{station: &radioCatalog[2]}
			localStreams.mu.Unlock()
			if answer, ok := MediaCommand(ctx, text); !ok || answer != "Продолжаю." || len(requests) != 1 || requests[0].Title != radioCatalog[2].Name || requests[0].URL == "" {
				t.Fatalf("%s: wrong source or action %q", text, answer)
			}
			StopMedia()
		}
	}
}
