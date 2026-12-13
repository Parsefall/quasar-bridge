package bridge

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"testing"

	"github.com/coder/websocket"
	device "github.com/skrashevich/quasar-go-genproto/proto/alice/protos/api/alicekit/common/device_state"
	request "github.com/skrashevich/quasar-go-genproto/proto/alice/protos/api/alicekit/events/alice_request"
	"google.golang.org/protobuf/proto"

	"quasarbridge/internal/reply"
	"quasarbridge/internal/sound"
	"quasarbridge/internal/wire"
)

type musicLogWriter chan string

func (w musicLogWriter) Write(data []byte) (int, error) {
	select {
	case w <- string(data):
	default:
	}
	return len(data), nil
}

func TestNativeMusicFailureDoesNotBlameModelOrPlayQueuedAudio(t *testing.T) {
	logs := make(musicLogWriter, 64)
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	n, _, down := soundSession(t, resolverFunc(func(ctx context.Context, _ string) (Resolution, error) {
		if err := sound.Play(ctx, sound.Request{URL: "https://audio.example/song.mp3"}); err != nil {
			t.Fatal(err)
		}
		return Resolution{Route: "music"}, errors.New("cannotfetchpage")
	}))
	defer n.Close()
	if err := n.Client(t.Context(), websocket.MessageBinary, soundInput("music-failure")); err != nil {
		t.Fatal(err)
	}
	for {
		f := nextSoundFrame(t, down)
		if r := f.Server.GetEvent().GetAliceResponse(); r != nil {
			if len(r.GetResponse().GetDirectives()) != 0 || r.GetVoiceResponse().GetOutputSpeech().GetText() != "Не удалось включить музыку с этой страницы." {
				t.Fatalf("response=%v", r)
			}
			break
		}
	}
	for len(logs) > 0 {
		var event struct {
			Message string `json:"msg"`
			Request string `json:"request"`
			Error   string `json:"error"`
		}
		if err := json.Unmarshal([]byte(<-logs), &event); err != nil {
			t.Fatal(err)
		}
		if event.Message == "native_music_failed" && event.Error == "cannotfetchpage" && event.Request != "" && event.Request != "music-failure" {
			return
		}
	}
	t.Fatal("music failure cause is missing from diagnostics")
}

func TestPlayerStateTypedAndRaw(t *testing.T) {
	state := &device.TDeviceState{AudioPlayer: &device.TDeviceState_TAudioPlayer{PlayerState: device.TDeviceState_TAudioPlayer_Playing.Enum(), OffsetMs: new(int32(12345)), CurrentlyPlaying: &device.TDeviceState_TAudioPlayer_TCurrentlyPlaying{StreamId: new("stream-1")}}}
	raw, err := proto.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []*request.TAliceRequestProto{{Request: &request.TAliceRequestProto_TRequest{DeviceStateType: &request.TAliceRequestProto_TRequest_DeviceState{DeviceState: state}}}, {Request: &request.TAliceRequestProto_TRequest{DeviceStateType: &request.TAliceRequestProto_TRequest_DeviceStateRaw{DeviceStateRaw: raw}}}} {
		got := nativePlaybackState(req)
		if !got.Present || !got.OffsetKnown || got.StreamID != "stream-1" || got.OffsetMS != 12345 || got.PlayerState != "Playing" {
			t.Fatalf("state=%+v", got)
		}
	}
	absent := nativePlaybackState(&request.TAliceRequestProto{Request: &request.TAliceRequestProto_TRequest{DeviceStateType: &request.TAliceRequestProto_TRequest_DeviceState{DeviceState: &device.TDeviceState{AudioPlayer: &device.TDeviceState_TAudioPlayer{CurrentlyPlaying: &device.TDeviceState_TAudioPlayer_TCurrentlyPlaying{StreamId: new("stream-1")}}}}}})
	if !absent.Present || absent.OffsetKnown {
		t.Fatalf("absent position became zero: %+v", absent)
	}
	if got := nativePlaybackState(&request.TAliceRequestProto{Request: &request.TAliceRequestProto_TRequest{DeviceStateType: &request.TAliceRequestProto_TRequest_DeviceStateRaw{DeviceStateRaw: []byte{255}}}}); got.Present {
		t.Fatal("malformed state treated asvalid")
	}
}

func TestNativePlaybackControlsAreSilent(t *testing.T) {
	for _, command := range []string{"pause", "stop"} {
		t.Run(command, func(t *testing.T) {
			n, up, down := soundSession(t, resolverFunc(func(ctx context.Context, _ string) (Resolution, error) {
				return Resolution{Route: "playback", Answer: "Пауза."}, sound.Play(ctx, sound.Request{Command: command})
			}))
			defer n.Close()
			if err := n.Client(t.Context(), websocket.MessageBinary, soundInput("pause")); err != nil {
				t.Fatal(err)
			}
			for {
				f := nextSoundFrame(t, down)
				if r := f.Server.GetEvent().GetAliceResponse(); r != nil {
					if r.GetVoiceResponse().GetShouldListen() {
						t.Fatal("playback control reopened listening")
					}
					if r.GetVoiceResponse().GetHasVoiceResponse() {
						t.Fatal("playercontrol synthesizedspeech")
					}
					d := r.GetResponse().GetDirectives()
					if len(d) != 1 || d[0].GetName() != "audio_stop" {
						t.Fatalf("directives=%v", d)
					}
					break
				}
			}
			for len(up) > 0 {
				if f := <-up; f.Kind() == "TtsGenerate" {
					t.Fatal("control causedTTS")
				}
			}
		})
	}
}

func TestPlaybackDirectivePreservesIdentityAndOffset(t *testing.T) {
	d, err := makeSoundDirective(sound.Request{URL: "https://audio.example/song.mp3", StreamID: "test-stream", Title: "Song", OffsetMS: 12000})
	if err != nil {
		t.Fatal(err)
	}
	p := d.GetPayload().AsMap()
	stream := p["stream"].(map[string]any)
	if stream["id"] != "test-stream" || stream["offset_ms"] != float64(12000) || p["set_pause"] != false || p["metadata"].(map[string]any)["title"] != "Song" {
		t.Fatalf("payload=%v", p)
	}
}

func TestOrionFirmwareShortcuts(t *testing.T) {
	for _, phrase := range []string{"пауза", "продолжи", "продолжай", "играй", "плей", "play"} {
		t.Run(phrase, func(t *testing.T) {
			n, up, down := soundSession(t, resolverFunc(func(context.Context, string) (Resolution, error) {
				t.Error("firmware transport shortcut reached generic resolver")
				return Resolution{Route: "yandex"}, nil
			}))
			n.VoiceCommand = func(context.Context, string) (string, bool) { t.Error("TextInput reached Live"); return "", false }
			n.MediaCommand = func(ctx context.Context, text string) (string, bool) {
				if !sound.Shortcut(ctx) || sound.MediaInput(ctx) != "" || sound.CurrentPlayback(ctx).StreamID != "existing" || text != phrase {
					t.Error("bad shortcut scope")
				}
				req := sound.Request{Command: "stop"}
				if text != "пауза" {
					req = sound.Request{URL: "http://127.0.0.1:8443/orion-media/bookmark.mp3", StreamID: "restored"}
				}
				if err := sound.Play(ctx, req); err != nil {
					t.Error(err)
				}
				return "Готово.", true
			}
			f := wire.Decode(soundInput("shortcut"), wire.ClientToServer)
			req := f.Client.GetEvent().GetTextInput().GetRequest()
			req.Event.Text = new(phrase)
			req.DeviceStateType = &request.TAliceRequestProto_TRequest_DeviceState{DeviceState: &device.TDeviceState{AudioPlayer: &device.TDeviceState_TAudioPlayer{CurrentlyPlaying: &device.TDeviceState_TAudioPlayer_TCurrentlyPlaying{StreamId: new("existing")}}}}
			if err := n.Client(t.Context(), websocket.MessageBinary, aa(f.Client)); err != nil {
				t.Fatal(err)
			}
			dirs := finalSoundDirectives(t, down)
			want := "audio_stop"
			if phrase != "пауза" {
				want = "audio_play"
			}
			if len(up) != 0 || len(dirs) != 1 || dirs[0].GetName() != want {
				t.Fatal(len(up), dirs)
			}
		})
	}
}

func TestOrionInPlacePlaybackReply(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		ack          bool
	}{
		{"next", "Готово.", true},
		{"seek", "Готово.", true},
		{"info", "Сейчас играет песня.", false},
		{"error", "Плеер не подтвердил переключение.", false},
		{"unmarked", "Готово.", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, up, down := soundSession(t, resolverFunc(func(context.Context, string) (Resolution, error) {
				t.Error("unexpected fallback")
				return Resolution{}, nil
			}))
			n.ShouldListen = true
			n.MediaCommand = func(ctx context.Context, _ string) (string, bool) {
				if tc.ack {
					reply.MarkPlayerAck(context.WithoutCancel(ctx))
				}
				return tc.answer, true
			}
			f := wire.Decode(soundInput("in-place"), wire.ClientToServer)
			req := f.Client.GetEvent().GetTextInput().GetRequest()
			req.Event.Text = new(tc.name)
			req.DeviceStateType = &request.TAliceRequestProto_TRequest_DeviceState{DeviceState: &device.TDeviceState{AudioPlayer: &device.TDeviceState_TAudioPlayer{}}}
			if err := n.Client(t.Context(), websocket.MessageBinary, aa(f.Client)); err != nil {
				t.Fatal(err)
			}
			for {
				frame := nextSoundFrame(t, down)
				r := frame.Server.GetEvent().GetAliceResponse()
				if r == nil {
					continue
				}
				v := r.GetVoiceResponse()
				if v.GetShouldListen() || v.GetHasVoiceResponse() == tc.ack || len(r.GetResponse().GetDirectives()) != 0 {
					t.Fatal("wrong response flags")
				}
				if tc.ack {
					if v.GetOutputSpeech().GetText() != "" {
						t.Fatal("spoken acknowledgment")
					}
					n.wg.Wait()
					if len(up) != 0 {
						t.Fatal("unwanted TTS request")
					}
				} else if v.GetOutputSpeech().GetText() != tc.answer || nextSoundFrame(t, up).Kind() != "TtsGenerate" {
					t.Fatal("missing speech")
				}
				break
			}
		})
	}
}

func TestOrionNewMusicHasOneCueBeforeAudio(t *testing.T) {
	n, up, down := soundSession(t, resolverFunc(func(ctx context.Context, _ string) (Resolution, error) {
		if err := sound.Play(ctx, sound.Request{URL: "http://127.0.0.1:8443/orion-media/start.mp3", StreamID: "start"}); err != nil {
			t.Error(err)
		}
		reply.MarkMediaStart(ctx)
		return Resolution{Route: "llm", Answer: "Включаю."}, nil
	}))
	n.ShouldListen = true
	if err := n.Client(t.Context(), websocket.MessageBinary, soundInput("start")); err != nil {
		t.Fatal(err)
	}
	for {
		r := nextSoundFrame(t, down).Server.GetEvent().GetAliceResponse()
		if r == nil {
			continue
		}
		v := r.GetVoiceResponse()
		dirs := r.GetResponse().GetDirectives()
		if !v.GetHasVoiceResponse() || v.GetShouldListen() || v.GetOutputSpeech().GetText() != "Включаю." || len(dirs) != 2 || dirs[0].GetName() != "tts_play_placeholder" || dirs[1].GetName() != "audio_play" {
			t.Fatal(r)
		}
		if nextSoundFrame(t, up).Kind() != "TtsGenerate" {
			t.Fatal("no cue")
		}
		break
	}
}
