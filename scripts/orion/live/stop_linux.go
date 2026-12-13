package main

import (
	"bufio"
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
)

// The optional worker only sees echo-cancelled frames from an active Live
// call. It cannot open the microphone. Never let a stalled recognizer block
// the chat or discard words (in particular, a preceding negation).
type stopListener struct {
	queue    chan block
	done     chan struct{}
	shutdown context.CancelFunc
	matched  atomic.Bool
	command  string
}

const stopDir = root + "/stop-ru"

func listenForStop(parent context.Context, endCall context.CancelFunc) (*stopListener, error) {
	if _, e := os.Lstat(stopDir); os.IsNotExist(e) {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(parent)
	cmd := start(ctx, stopDir+"/listen")
	if os.Getenv("ORION_STATION_COMMANDS") == "1" {
		cmd.Args = append(cmd.Args, "--commands")
	}
	cmd.Dir = stopDir
	cmd.Env = []string{"LD_LIBRARY_PATH=" + stopDir, "OPENBLAS_NUM_THREADS=1", "OMP_NUM_THREADS=1", "ORION_OUTPUT_FLAG=" + outputFlag}
	input, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		input.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		cancel()
		input.Close()
		output.Close()
		return nil, err
	}
	l := &stopListener{queue: make(chan block, 180), done: make(chan struct{}), shutdown: cancel}
	go func() {
		defer input.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case frame := <-l.queue:
				if _, err := input.Write(frame[:]); err != nil {
					return
				}
			}
		}
	}()
	go func() {
		defer close(l.done)
		scan := bufio.NewScanner(output)
		for scan.Scan() {
			if ctx.Err() != nil {
				break
			}
			line := scan.Text()
			if line == "stop" {
				l.matched.Store(true)
				break
			}
			if text, ok := strings.CutPrefix(line, "command "); ok && os.Getenv("ORION_STATION_COMMANDS") == "1" {
				if cmd := stationCommand(text); cmd != "" && checkMute() == nil {
					l.command = cmd
					break
				}
			}
		}
		// With the module installed, loss of the local stop control ends the call.
		if ctx.Err() == nil {
			endCall()
		}
		cancel()
		_ = cmd.Wait()
	}()
	return l, nil
}

func (l *stopListener) send(b block) error {
	if l == nil {
		return nil
	}
	select {
	case l.queue <- b:
		return nil
	default:
		return errors.New("stop listener fell behind")
	}
}
func (l *stopListener) close() {
	if l != nil {
		l.shutdown()
		<-l.done
	}
}
