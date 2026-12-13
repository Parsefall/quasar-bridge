package bridge

import (
	response "github.com/skrashevich/quasar-go-genproto/proto/alice/protos/api/alicekit/events/alice_response"
	"testing"
)

func TestOrionQueueOwnership(t *testing.T) {
	r := &response.TAliceResponseProto{Response: &response.TAliceResponseProto_TResponse{}}
	keep := &soundDirective{Type: "client_action", Name: "tts_play_placeholder"}
	play := &soundDirective{Type: "client_action", Name: "audio_play"}
	next := &soundDirective{Type: "server_action", Name: "@@mm_stack_engine_get_next"}
	r.Response.Directives = []*soundDirective{keep, play}
	if suppressAutoNext(r) || len(r.Response.Directives) != 2 {
		t.Fatal("unrelated response modified")
	}
	r.Response.Directives = append(r.Response.Directives, next)
	if !suppressAutoNext(r) || len(r.Response.Directives) != 1 || r.Response.Directives[0] != keep {
		t.Fatal("native queue leaked")
	}
	if suppressAutoNext(nil) {
		t.Fatal("empty response")
	}
}
