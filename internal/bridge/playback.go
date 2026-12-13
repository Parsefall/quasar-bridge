package bridge

import (
	device "github.com/skrashevich/quasar-go-genproto/proto/alice/protos/api/alicekit/common/device_state"
	request "github.com/skrashevich/quasar-go-genproto/proto/alice/protos/api/alicekit/events/alice_request"
	"google.golang.org/protobuf/proto"

	"quasarbridge/internal/sound"
)

func nativePlaybackState(req *request.TAliceRequestProto) sound.PlaybackState {
	r := req.GetRequest()
	state := r.GetDeviceState()
	if state == nil {
		raw := r.GetDeviceStateRaw()
		if len(raw) == 0 || len(raw) > 1<<20 {
			return sound.PlaybackState{}
		}
		state = new(device.TDeviceState)
		if proto.Unmarshal(raw, state) != nil {
			return sound.PlaybackState{}
		}
	}
	p := state.GetAudioPlayer()
	info := sound.DeviceInfo{
		Volume: state.SoundLevel, VolumeMax: state.SoundMaxLevel, SoundMuted: state.SoundMuted, MicMuted: state.MicsMuted, DND: state.DNDEnabled,
	}
	if bt := state.GetBluetooth(); bt != nil {
		info.BluetoothConnections = new(len(bt.GetCurrentConnections()))
	}
	if timers := state.GetTimers(); timers != nil {
		info.ActiveTimers = new(len(timers.GetActiveTimers()))
	}
	if alarm := state.GetAlarmState(); alarm != nil {
		info.AlarmRinging = alarm.CurrentlyPlaying
	}
	return sound.PlaybackState{Present: true, Device: info, Title: p.GetCurrentlyPlaying().GetTitle(), Subtitle: p.GetCurrentlyPlaying().GetSubTitle(), DurationMS: int64(p.GetDurationMs()), OffsetKnown: p != nil && p.OffsetMs != nil, StreamID: p.GetCurrentlyPlaying().GetStreamId(), OffsetMS: max(0, int64(p.GetOffsetMs())), PlayerState: p.GetPlayerState().String()}
}
