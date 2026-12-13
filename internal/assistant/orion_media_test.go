package assistant

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"quasarbridge/internal/llm"
	"quasarbridge/internal/reply"
	"quasarbridge/internal/sound"
)

func mediaConfig() MCPServerConfig {
	return MCPServerConfig{Name: "media", Transport: "orion_media", AllowedTools: []string{"search_radio", "play_radio", "play_yandex_music"}}
}

func TestOrionMediaRoutes(t *testing.T) {
	for _, s := range []string{"не включай видео на ютубе", "Включи на YouTube https://example.com", "Что за видео на Ютубе", "Поставь на ютубе Кино и позвони маме", "Включи мою волну"} {
		if q := modelBrowserQuery(mediaText(s), "Кино"); q != "" {
			t.Errorf("%q => %q", s, q)
		}
	}
	if got := modelBrowserQuery("включи еще раз баттл", "Кубок МЦ: Yanix / Obladaet"); got != "Кубок МЦ Yanix Obladaet" {
		t.Fatal(got)
	}
	for _, s := range []string{"Алиса, включи песню Кино Группа крови", "Поставь мою волну!", "Поставь альбом Кино", "включи музыку"} {
		if !musicRequest(s) {
			t.Errorf("rejected %q", s)
		}
	}
	for _, s := range []string{"кто написал песню", "включи свет", "включи песню в ВК", "включи трек ВКонтакте", "включи песню из VK", "не включай музыку", "включи музыку на ютубе", "включи музыку без подписки", "включи песню и позвони маме", "включи песню и поставь будильник", "включи песню на YouTube", "поставь трек и отправь сообщение", "включи навык музыка", "включи радио", "включи музыку и выключи свет"} {
		if musicRequest(s) {
			t.Errorf("unsafe handoff %q", s)
		}
	}
}
func TestOrionMediaDiscovery(t *testing.T) {
	cfg := mediaConfig()
	status, err := CheckMCP(t.Context(), []MCPServerConfig{cfg})
	if err != nil || len(status) != 1 || status[0].Tools != 3 {
		t.Fatal(status, err)
	}
	for _, bad := range []func(*MCPServerConfig){
		func(c *MCPServerConfig) { c.AllowedTools = nil },
		func(c *MCPServerConfig) { c.Command = "anything" },
		func(c *MCPServerConfig) { c.URL = "https://example.org" },
		func(c *MCPServerConfig) { c.AllowPrivateHistory = true },
		func(c *MCPServerConfig) { c.AllowedTools = []string{"execute"} },
	} {
		c := mediaConfig()
		bad(&c)
		if validateMCP([]MCPServerConfig{c}) == nil {
			t.Fatalf("invalid config %+v", c)
		}
	}
}
func TestOrionMediaBoundToRequest(t *testing.T) {
	tools := &Tools{Config: Config{MCPServers: []MCPServerConfig{mediaConfig()}}}
	for _, tc := range []struct {
		input, action, args string
		ok                  bool
	}{
		{"включи музыку", "play_yandex_music", "{}", true},
		{"включи трек", "play_yandex_music", `{"text":"включи что-то ещё"}`, false},
		{"который час", "play_yandex_music", "{}", false},
		{"", "play_yandex_music", "{}", false},
		{"включи радио рок", "play_radio", `{"station_id":"rock"}`, true},
		{"включи радио рок", "play_radio", `{"station_id":"https://example.org"}`, false},
		{"какие есть радио", "play_radio", `{"station_id":"rock"}`, false},
		{"какие есть радио", "search_radio", `{"query":"рок"}`, true},
	} {
		t.Run(tc.input+tc.action, func(t *testing.T) {
			var tracks []sound.Request
			ctx := sound.WithPlayer(sound.WithMediaInput(t.Context(), tc.input), func(_ context.Context, r sound.Request) error { tracks = append(tracks, r); return nil })
			s, close := tools.ForRequest(ctx)
			defer close()
			name := mcpAlias("media", tc.action)
			ctx = reply.WithPolicy(ctx)
			result, err := s.Call(ctx, name, tc.args)
			if reply.MediaStart(ctx) != (tc.ok && tc.action == "play_radio") {
				t.Fatal("incorrect cue")
			}
			if (err == nil) != tc.ok {
				t.Fatal(result, err)
			}
			if tc.ok && tc.action == "play_radio" {
				if a, ok := result.(mediaAction); !ok || a.answer != "Включаю." {
					t.Fatal(result)
				}
				_, _ = s.Call(ctx, name, tc.args)
				if len(tracks) != 1 || !strings.HasPrefix(tracks[0].URL, "http://127.0.0.1:8443/orion-media/") || tracks[0].StreamID == "" {
					t.Fatal(tracks)
				}
			} else if len(tracks) != 0 {
				t.Fatal("unexpected playback")
			}
			if tc.action == "search_radio" {
				text := fmt.Sprint(result)
				if !strings.Contains(text, "nashe") || strings.Contains(text, "https://") {
					t.Fatal(text)
				}
			}
		})
	}
}

type mediaChat struct {
	calls      int
	name, args string
}

func (c *mediaChat) Chat(_ context.Context, _ []llm.Message, _ []llm.Tool) (llm.Message, error) {
	c.calls++
	return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "id", Type: "function", Function: llm.FunctionCall{Name: mcpAlias("media", c.name), Arguments: c.args}}}}, nil
}
func TestOrionMediaTerminal(t *testing.T) {
	for _, yandex := range []bool{false, true} {
		fake := &mediaChat{name: "play_radio", args: `{"station_id":"rock"}`}
		input := "включи радио рок"
		if yandex {
			fake.name = "play_yandex_music"
			fake.args = "{}"
			input = "включи мою волну"
		}
		agent := &Agent{Client: fake, Tools: &Tools{Config: Config{MCPServers: []MCPServerConfig{mediaConfig()}}}, MaxRounds: 3, MaxCalls: 4}
		ctx := sound.WithPlayer(sound.WithMediaInput(t.Context(), input), func(_ context.Context, r sound.Request) error { return nil })
		answer, err := agent.Complete(ctx, []llm.Message{{Role: "user", Content: input}}, false)
		if fake.calls != 1 || (yandex && !errors.Is(err, sound.ErrYandexMusic)) || (!yandex && (err != nil || answer == "")) {
			t.Fatal(fake.calls, answer, err)
		}
	}
}

func TestOrionYouTubeFollowup(t *testing.T) {
	if mediaSeekText("поставь баттл яникса против обладает") != "" {
		t.Fatal("named battle treated as a seek")
	}
	cfg := mediaConfig()
	cfg.AllowedTools = []string{"play_youtube"}
	tools := &Tools{Config: Config{MCPServers: []MCPServerConfig{cfg}}}
	for _, tc := range []struct {
		text, args string
		ok         bool
	}{
		{"включи кубок мц", `{"query":"Кубок МЦ"}`, true},
		{"поставь баттл яникса против обладает", `{"query":"Yanix vs Obladaet"}`, true},
		{"яникс против обладает", `{"query":"Кубок МЦ Яникс против Обладает"}`, true},
		{"включи на ютубе ролик кубок мц", "{}", false},
		{"включи кубок мц", `{"query":"Кубок МЦ: Yanix vs Obladaet"}`, true},
		{"не включай видео", `{"query":"test"}`, false},
		{"что за трек", `{"query":"test"}`, false},
		{"запусти ролик", `{"query":"https://example.com"}`, false},
		{"включи на ютубе кубок мц", `{"url":"bad"}`, false},
		{"", `{"query":"test"}`, false},
	} {
		ctx := sound.WithMediaInput(sound.SimulateMedia(t.Context()), tc.text)
		set, close := tools.ForRequest(ctx)
		_, err := set.Call(ctx, mcpAlias("media", "play_youtube"), tc.args)
		close()
		if (err == nil) != tc.ok {
			t.Fatal(tc.text, err)
		}
	}
}

func TestOrionVKMusicTool(t *testing.T) {
	cfg := mediaConfig()
	cfg.AllowedTools = []string{"play_vk_music"}
	tools := &Tools{Config: Config{MCPServers: []MCPServerConfig{cfg}}}
	for _, tc := range []struct {
		text, args string
		ok         bool
	}{
		{"включи в ВК трек группы Кино", `{"query":"Кино Группа крови"}`, true},
		{"группа крови", `{"query":"Кино Группа крови"}`, true},
		{"что за песня играет в ВК", `{"query":"Кино"}`, false},
		{"не включай ВК", `{"query":"Кино"}`, false},
		{"включи в ВК", `{"query":"https://example.com"}`, false},
		{"включи в ВК", `{"query":"Кино","url":"other"}`, false},
		{"включи в ВК", `{}`, false},
	} {
		ctx := sound.WithMediaInput(sound.SimulateMedia(t.Context()), tc.text)
		set, done := tools.ForRequest(ctx)
		result, err := set.Call(ctx, mcpAlias("media", "play_vk_music"), tc.args)
		done()
		if (err == nil) != tc.ok {
			t.Fatal(tc.text, err)
		}
		if tc.ok {
			action, ok := result.(mediaAction)
			if !ok || action.yandex || !strings.Contains(action.answer, "VK") {
				t.Fatal("wrong media action", result)
			}
		}
	}
}

func TestOrionStationAlarm(t *testing.T) {
	cfg := mediaConfig()
	cfg.AllowedTools = []string{"station_alarm"}
	tools := &Tools{Config: Config{MCPServers: []MCPServerConfig{cfg}}}
	for _, tc := range []struct {
		text, args string
		ok         bool
	}{
		{"разбуди меня завтра в семь", "{}", true},
		{"поставь будильник на 07:30", "{}", true},
		{"какие у меня будильники", "{}", true},
		{"отмени будильник на восемь", "{}", true},
		{"поставь громкость будильника на пять", "{}", true},
		{"какая музыка на будильнике", "{}", true},
		{"поставь песню кино группа крови на будильник", "{}", true},
		{"разбуди меня песней группы кино в семь утра", "{}", true},
		{"поставь трек из вк на будильник", "{}", false},
		{"включи песню и проверь будильник", "{}", false},
		{"не ставь будильник", "{}", false},
		{"расскажи про будильник", "{}", false},
		{"включи свет", "{}", false},
		{"поставь будильник и включи свет", "{}", false},
		{"разбуди меня в восемь", `{"text":"выключи музыку"}`, false},
		{"", "{}", false},
	} {
		ctx := sound.WithMediaInput(sound.SimulateMedia(t.Context()), tc.text)
		set, close := tools.ForRequest(ctx)
		result, err := set.Call(ctx, mcpAlias("media", "station_alarm"), tc.args)
		close()
		if (err == nil) != tc.ok {
			t.Fatal(tc.text, err)
		}
		if tc.ok {
			a, ok := result.(mediaAction)
			if !ok || !a.alarm || a.yandex {
				t.Fatal(result)
			}
		}
	}
}
