//go:build !linux

package main

import "context"

func newVoiceChat(ctx context.Context) *voiceChat {
	return &voiceChat{root: ctx, enabled: func() bool { return false }}
}
