package assistant

import (
	"quasarbridge/internal/sound"
	"testing"
)

func TestOrionPublicMusicTool(t *testing.T) {
	cfg := mediaConfig()
	cfg.AllowedTools = []string{"play_audius"}
	tools := &Tools{Config: Config{MCPServers: []MCPServerConfig{cfg}}}
	for _, tc := range []struct {
		text, q string
		ok      bool
	}{
		{"включи на аудиус пианино", "piano", true},
		{"включи музыку без компьютера", "lofi", true},
		{"включи бесплатно джаз", "jazz", true},
		{"поставь трек в вк без подписки", "piano", false},
		{"поставь на ютубе без пк", "piano", false},
		{"включи на аудиус", "https://example.org/", false},
		{"включи музыку на аудиус и позвони маме", "jazz", false},
		{"что сейчас играет в аудиус", "test", false},
		{"не включай музыку на аудиус", "piano", false},
		{"включи музыку", "piano", false},
	} {
		ctx := sound.WithMediaInput(sound.SimulateMedia(t.Context()), tc.text)
		set, close := tools.ForRequest(ctx)
		_, err := set.Call(ctx, mcpAlias("media", "play_audius"), `{"query":"`+tc.q+`"}`)
		close()
		if (err == nil) != tc.ok {
			t.Fatal(tc.text, err)
		}
	}
}
