// Package sound scopes playback to the speaker handling the current request.
package sound

import (
	"context"
	"errors"
	"strings"
	"uuid"
)

type Request struct {
	Sound    string `json:"sound,omitempty"`
	URL      string `json:"url,omitempty"`
	Command  string `json:"command,omitempty"`
	StreamID string `json:"stream_id,omitempty"`
	Title    string `json:"title,omitempty"`
	OffsetMS int64  `json:"offset_ms,omitzero"`
}

// Only explicit fields from the current speaker request. Never pass the
// raw device state, identities, or timer contents to a model.
type DeviceInfo struct {
	Volume               *uint32 `json:"volume,omitempty"`
	VolumeMax            *uint32 `json:"volume_max,omitempty"`
	SoundMuted           *bool   `json:"sound_muted,omitempty"`
	MicMuted             *bool   `json:"mic_muted,omitempty"`
	DND                  *bool   `json:"do_not_disturb,omitempty"`
	BluetoothConnections *int    `json:"bluetooth_connections,omitempty"`
	ActiveTimers         *int    `json:"active_timers,omitempty"`
	AlarmRinging         *bool   `json:"alarm_ringing,omitempty"`
}

type PlaybackState struct {
	Device          DeviceInfo
	Title, Subtitle string
	DurationMS      int64
	Present         bool
	OffsetKnown     bool
	StreamID        string
	OffsetMS        int64
	PlayerState     string
}
type playbackKey struct{}

func WithPlaybackState(ctx context.Context, state PlaybackState) context.Context {
	return context.WithValue(ctx, playbackKey{}, state)
}
func CurrentPlayback(ctx context.Context) PlaybackState {
	s, _ := ctx.Value(playbackKey{}).(PlaybackState)
	return s
}

// Quasar stream identifiers use Yandex TGUID spelling (8-8-8-8).
func NewStreamID() string {
	h := strings.ReplaceAll(uuid.NewV4().String(), "-", "")
	return h[:8] + "-" + h[8:16] + "-" + h[16:24] + "-" + h[24:]
}

type playerKey struct{}

func HasPlayer(ctx context.Context) bool {
	player, ok := ctx.Value(playerKey{}).(func(context.Context, Request) error)
	return ok && player != nil
}

func WithPlayer(ctx context.Context, player func(context.Context, Request) error) context.Context {
	return context.WithValue(ctx, playerKey{}, player)
}

func Play(ctx context.Context, request Request) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	player, ok := ctx.Value(playerKey{}).(func(context.Context, Request) error)
	if !ok || player == nil {
		return errors.New("play_sound requires a current speaker request")
	}
	return player(ctx, request)
}
