package sound

import (
	"context"
	"errors"
)

// Only a pending native ASR request (or an isolated diagnostics simulation)
// can be handed back to the native service. Text from the model,
// dialogue history, tools or web pages must never become a speaker command.
type mediaInputKey struct{}
type simulationKey struct{}

func SimulateMedia(ctx context.Context) context.Context {
	return context.WithValue(ctx, simulationKey{}, true)
}
func Simulated(ctx context.Context) bool {
	simulate, _ := ctx.Value(simulationKey{}).(bool)
	return simulate
}

func WithMediaInput(ctx context.Context, original string) context.Context {
	return context.WithValue(ctx, mediaInputKey{}, original)
}
func MediaInput(ctx context.Context) string {
	original, _ := ctx.Value(mediaInputKey{}).(string)
	return original
}

var ErrStationAlarm = errors.New("continue the original speaker alarm request")
var ErrYandexMusic = errors.New("continue the original speaker music request")

// Firmware shortcuts can be executed and acknowledged locally before the
// speaker cancels its TextInput. This marker grants no voice or MCP access.
type shortcutKey struct{}

func WithShortcut(ctx context.Context) context.Context {
	return context.WithValue(ctx, shortcutKey{}, true)
}
func Shortcut(ctx context.Context) bool { v, _ := ctx.Value(shortcutKey{}).(bool); return v }
