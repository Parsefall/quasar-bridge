package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"time"

	mp3 "github.com/hajimehoshi/go-mp3"
	"quasarbridge/internal/assistant"
	"quasarbridge/internal/bridge"
)

func livePlayback(root context.Context, engine bridge.Resolver) liveDispatch {
	return func(ctx context.Context, text string) error {
		ticket, err := bridge.LiveMusic(ctx, engine, text)
		if err != nil {
			if ctx.Err() == nil {
				playCue(ctx, "cue01.pcm")
			}
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A native stop closes the ticket. The Live controller and its mic
		// have already exited. No microphone is available to this player.
		go func() {
			err := assistant.PlayLiveTicket(root, ticket, func(c context.Context, src io.Reader) error {
				return decodeLive(c, src, func(rate int, pcm io.Reader) error {
					playCue(c, "cue00.pcm")
					slog.Info("live_music_pcm", "rate", rate)
					return pcmOutput(c, rate, 2, pcm)
				})
			})
			slog.Info("live_music_finished", "failed", err != nil && !errors.Is(err, context.Canceled))
		}()
		return nil
	}
}

func decodeLive(ctx context.Context, src io.Reader, sink func(int, io.Reader) error) (err error) {
	// Keep decoder failures in an independent stream from terminating Bridge.
	defer func() {
		if recover() != nil {
			err = errors.New("invalid live audio")
		}
	}()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	decoder, err := mp3.NewDecoder(src)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch decoder.SampleRate() {
	case 32000, 44100, 48000:
		return sink(decoder.SampleRate(), decoder)
	}
	return errors.New("unsupported sample rate")
}

func playCue(parent context.Context, name string) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	f, err := os.Open("/data/opt/alisa-standalone/" + name)
	if err != nil {
		return
	}
	defer f.Close()
	_ = pcmOutput(ctx, 16000, 1, io.LimitReader(f, 160000))
}

type guardedAudio struct{ r io.Reader }

func (g guardedAudio) Read(p []byte) (n int, err error) {
	defer func() {
		if recover() != nil {
			n = 0
			err = errors.New("invalid live audio frame")
		}
	}()
	return g.r.Read(p)
}

func pcmOutput(ctx context.Context, rate, channels int, pcm io.Reader) error {
	cmd := exec.CommandContext(ctx, "/usr/bin/aplay", "-q", "-D", "speakers", "-t", "raw", "-f", "S16_LE", "-r", strconv.Itoa(rate), "-c", strconv.Itoa(channels), "--period-size=960", "--buffer-size=3840")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/root", "XDG_RUNTIME_DIR=/run/pipewire", "PIPEWIRE_RUNTIME_DIR=/run/pipewire"}
	// os/exec copies non-file stdin on its own goroutine. Guard reads
	// there as well as during decoder creation.
	cmd.Stdin = guardedAudio{pcm}
	cmd.WaitDelay = time.Second
	return cmd.Run()
}
