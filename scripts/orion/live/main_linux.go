package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	root       = "/data/opt/alisa-standalone"
	client     = root + "/bin/alisa-standalone"
	state      = root + "/state"
	runtimeDir = "/tmp/alisa-standalone"
	micSocket  = runtimeDir + "/microphone.sock"
	outputFlag = runtimeDir + "/orion-output"
)

var errMute = errors.New("microphone off or switch unavailable")

func checkMute() error {
	b, err := os.ReadFile("/sys/kernel/debug/gpio")
	if err != nil || !enabled(string(b)) {
		return errMute
	}
	return nil
}

type counters struct {
	Rejected   int `json:"uplink_rejected"`
	MaxGapMS   int `json:"max_arrival_gap_ms"`
	Sent       int `json:"sent"`
	Connection struct {
		Peer string `json:"peer_state"`
		ICE  string `json:"ice_state"`
	} `json:"connection"`
	ServerClose struct {
		Reason string `json:"reason"`
	} `json:"server_close"`
	Microphone int `json:"microphone_frames"`
	Nonzero    int `json:"microphone_nonzero"`
	Audible    int `json:"audible_blocks"`
	Received   int `json:"received"`
	Underruns  int `json:"alsa_underruns"`
}
type status struct {
	Phase     string   `json:"phase"`
	Error     string   `json:"error"`
	Connected bool     `json:"agent_connected"`
	Login     bool     `json:"login_saved"`
	PID       int      `json:"pid"`
	Calls     int      `json:"calls"`
	Audio     counters `json:"audio"`
	Last      counters `json:"last_call"`
	Native    struct {
		Focus int `json:"focus_ready"`
	} `json:"native"`
}

func control(ctx context.Context, action string) (s status, err error) {
	bounded, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(bounded, client, action, state)
	out, e := cmd.Output()
	if e != nil {
		return s, errors.New("voice control unavailable")
	}
	if action == "status" {
		if json.Unmarshal(out, &s) != nil {
			return s, errors.New("invalid status")
		}
	} else {
		var reply struct {
			OK bool `json:"ok"`
		}
		if json.Unmarshal(out, &reply) != nil || !reply.OK {
			return s, errors.New("request rejected")
		}
	}
	return
}

func wait(ctx context.Context, pid int, active bool, timeout time.Duration) error {
	until := time.Now().Add(timeout)
	for time.Now().Before(until) {
		if e := checkMute(); e != nil {
			return e
		}
		if s, err := control(ctx, "status"); err == nil {
			if s.PID != pid {
				return errors.New("another voice instance")
			}
			if !s.Login {
				return errors.New("no voice login")
			}
			if s.Phase == "idle" && s.Error != "" {
				return errors.New("voice client: " + s.Error)
			}
			if !active && s.Connected && s.Phase == "idle" && s.Calls == 0 {
				return nil
			}
			if active && s.Connected && s.Phase == "active" && s.Calls == 1 && s.Native.Focus == 1 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(180 * time.Millisecond):
		}
	}
	return errVoiceStartup
}

func start(ctx context.Context, name string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, args...)
	c.Dir = root
	c.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	return c
}

func stop(c *exec.Cmd) {
	_ = c.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() { _ = c.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2500 * time.Millisecond):
		_ = c.Process.Kill()
		<-done
	}
}

func monitor(ctx context.Context, cancel context.CancelCauseFunc, pid, attempt int, duplex bool) {
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	var progress streamProgress
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		s, e := control(ctx, "status")
		if checkMute() != nil {
			cancel(errMute)
			return
		}
		if s.Calls == attempt {
			s.Calls = 1
		} else {
			s.Calls = 0
		}
		if active, reason := callState(s, e, pid); !active {
			cancel(reason)
			return
		}
		if err := progress.check(time.Now(), s.Audio); err != nil && (duplex || !errors.Is(err, errNoUplink)) {
			cancel(err)
			return
		}
	}
}

func badConnection(s string) bool {
	switch s {
	case "disconnected", "failed", "closed":
		return true
	}
	return false
}

func capture(ctx context.Context, talk bool, echo *echoPipe, listener *stopListener, report *callReport) error {
	if e := checkMute(); e != nil {
		return e
	}
	var conn net.Conn
	var err error
	if talk {
		conn, err = net.DialTimeout("unixgram", micSocket, time.Second)
		if err != nil {
			return errors.New("no microphone receiver")
		}
		defer conn.Close()
	}
	rec := micRecorder(ctx)
	pipe, e := rec.StdoutPipe()
	if e != nil {
		return e
	}
	defer pipe.Close()
	if e = rec.Start(); e != nil {
		return e
	}
	defer stop(rec)
	var raw [rawSize]byte
	var source micReader
	p := newProcessor()
	var health micHealth
	var sent, blocked, frames int
	var lastSpeech time.Time
	if echo != nil && report != nil {
		defer func() { report.EchoLagMS, report.EchoCorrelation = echo.timing.estimate() }()
	}
	defer func() {
		fmt.Printf("local frames=%d sent=%d blocked=%d channel=%d peak_rms=", frames, sent, blocked, p.selected)
		for _, v := range p.max {
			fmt.Printf(" %.0f", math.Round(v))
		}
		fmt.Println()
	}()
	for ctx.Err() == nil {
		if e = source.read(pipe, &raw); e != nil {
			if ctx.Err() != nil {
				break
			}
			return errors.New("audio input ended")
		}
		frames++
		if e = checkMute(); e != nil {
			return e
		}
		if talk {
			b, e := os.ReadFile(outputFlag)
			if e != nil || !transmitting(string(b)) {
				lastSpeech = time.Now()
			}
			if echo == nil && time.Since(lastSpeech) < 180*time.Millisecond {
				blocked++
				p.clear()
				continue
			}
		}
		pcm, level := p.frame(&raw)
		if !talk {
			if frames == 100 {
				return nil
			}
			continue
		}
		if echo != nil {
			if report != nil && pcm != (block{}) {
				report.Input++
			}
			pcm, e = echo.process(pcm, time.Since(lastSpeech) < 180*time.Millisecond)
			if e != nil {
				if ctx.Err() != nil {
					break
				}
				return e
			}
			if e = checkMute(); e != nil {
				return e
			}
			if report != nil {
				report.Channel = p.selected
				report.Changes = p.changes
				report.Playback, report.Overlap = echo.active, echo.overlap
				report.Boosted, report.Resync = echo.boosted, echo.jumps
				report.Frames = frames
				if pcm != (block{}) {
					report.Processed++
				}
				if frames == 100 || frames%500 == 0 {
					report.EchoLagMS, report.EchoCorrelation = echo.timing.estimate()
					report.save()
				}
			}
			if e = health.check(level, pcm); e != nil {
				return e
			}
		}
		if ctx.Err() != nil {
			break
		}
		if e = listener.send(pcm); e != nil {
			return e
		}
		_ = conn.SetWriteDeadline(time.Now().Add(25 * time.Millisecond))
		if _, e = conn.Write(pcm[:]); e != nil {
			return errVoiceWrite
		}
		sent++
	}
	if frames == 0 || (!talk && frames < 100) {
		return errors.New("incomplete audio input")
	}
	if talk && sent == 0 {
		return errors.New("no audio delivered")
	}
	return nil
}

func talk(ctx context.Context, length time.Duration, duplex bool) (result error) {
	report := &callReport{Stage: "init"}
	report.save()
	defer func() { report.finish(result) }()
	if e := checkMute(); e != nil {
		return e
	}
	if _, err := os.Lstat(micSocket); !os.IsNotExist(err) {
		return errors.New("voice socket in use")
	}
	var listener *stopListener
	if length == 0 && duplex {
		session, cancel := context.WithCancel(ctx)
		defer cancel()
		ctx = session
		var err error
		listener, err = listenForStop(ctx, cancel)
		if err != nil {
			return err
		}
		defer func() {
			listener.close()
			if listener != nil && listener.matched.Load() {
				writeResult("voice-stop")
			} else if listener != nil && listener.command != "" && checkMute() == nil && os.Getenv("ORION_STATION_COMMANDS") == "1" {
				writeResult("handoff")
				fmt.Println("station-command", listener.command)
				result = nil
			}
		}()
	}
	if e := os.WriteFile(outputFlag, []byte("block\n"), 0600); e != nil {
		return e
	}
	conf := "/usr/share/alsa/alsa.conf"
	var echo *echoPipe
	if duplex {
		var e error
		echo, e = newEcho(ctx)
		if e != nil {
			return e
		}
		defer echo.close()
		defer echo.report()
		conf = echoConf
	}
	// Stop the microphone first. Give the client time to release focus and unlink
	// its socket even when the session was closed with a signal.
	daemon := start(context.WithoutCancel(ctx), client, "serve", state)
	report.Stage = "daemon"
	report.save()
	daemon.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=/root", "ALISA_ICE_BIND_ADDRESS=0.0.0.0", "ALSA_CONFIG_PATH=" + conf, "ALISA_LED_STYLE=red", "XDG_RUNTIME_DIR=/run/pipewire", "PIPEWIRE_RUNTIME_DIR=/run/pipewire"}
	if e := daemon.Start(); e != nil {
		return e
	}
	defer stop(daemon)
	pid := daemon.Process.Pid
	if e := wait(ctx, pid, false, 7*time.Second); e != nil {
		return e
	}
	report.Stage = "connecting"
	report.save()
	if _, e := control(ctx, "open"); e != nil {
		return e
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		s, e := control(cleanup, "status")
		if e == nil && s.PID == pid {
			report.clientResult(s)
			if s.Phase != "idle" {
				_, _ = control(cleanup, "close")
				fmt.Printf("call: %+v\n", s.Audio)
				writeResult("local")
				time.Sleep(650 * time.Millisecond)
			} else {
				fmt.Printf("closed: %+v\n", s.Last)
				reason := s.Last.ServerClose.Reason
				switch reason {
				case "normal", "client_request", "timeout", "session_expired", "cap_reached", "error":
					writeResult("server-" + reason)
				default:
					writeResult("client-idle")
				}
				time.Sleep(300 * time.Millisecond)
			}
		}
	}()
	if e := wait(ctx, pid, true, 35*time.Second); e != nil {
		return e
	}
	if echo != nil {
		report.Stage = "playback"
		if err := echo.waitReady(ctx); err != nil {
			return err
		}
	}
	if length == 0 && duplex {
		// If we lose the indicator, stop the call as well.
		var abort context.CancelCauseFunc
		ctx, abort = context.WithCancelCause(ctx)
		defer abort(nil)
		lightsOff, err := startRing(ctx, abort)
		if err != nil {
			return err
		}
		defer lightsOff()
		report.Stage = "announce"
		report.save()
		if err := announce(ctx); err != nil {
			return err
		}
		// The user or server can end the call during the cue.
		s, err := control(ctx, "status")
		if active, reason := callState(s, err, pid); !active {
			return reason
		}
		if err := echo.waitReady(ctx); err != nil {
			return err
		}
	}
	fmt.Println("Voice active")
	report.Stage = "active"
	report.save()
	writeResult("active")
	callCtx, done := sessionContext(ctx, length)
	defer done()
	for attempt := 1; ; attempt++ {
		if attempt > 1 {
			if err := resumeVoice(callCtx, pid, attempt, echo, report); err != nil {
				return err
			}
		}
		started := time.Now()
		audioCtx, stopAudio := context.WithCancelCause(callCtx)
		go monitor(audioCtx, stopAudio, pid, attempt, duplex)
		err := capture(audioCtx, true, echo, listener, report)
		cause := context.Cause(audioCtx)
		stopAudio(nil)
		if cause != nil && !errors.Is(cause, context.Canceled) && !errors.Is(cause, context.DeadlineExceeded) {
			err = cause
		}
		if length != 0 || !duplex || callCtx.Err() != nil || (listener != nil && listener.matched.Load()) || time.Since(started) < 15*time.Second || (attempt > 1 && time.Since(started) < 90*time.Second) {
			return err
		}
		current, readErr := control(callCtx, "status")
		if readErr != nil || checkMute() != nil || !retryVoice(current, pid, attempt, err) {
			return err
		}
		report.Previous = "transport_failure"
		if errors.Is(err, errDownlink) {
			report.Previous = "downlink_stalled"
		}
		report.Retries++
		report.Stage = "reconnecting"
		report.save()
	}

}

func writeResult(value string) {
	_ = os.WriteFile(runtimeDir+"/orion-state", []byte(value+"\n"), 0600)
}

func sessionContext(ctx context.Context, length time.Duration) (context.Context, context.CancelFunc) {
	if length == 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, length)
}

func run() error {
	if len(os.Args) != 2 {
		return errors.New("use check, level, talk, duplex or conversation")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	if err := os.Mkdir(runtimeDir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	for _, path := range []string{root, runtimeDir, state} {
		fi, e := os.Lstat(path)
		if e != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != 0 {
			return errors.New("private voice directory required")
		}
	}
	b, e := os.ReadFile("/proc/device-tree/compatible")
	if e != nil || !strings.Contains("\x00"+string(b), "\x00yandex,orion\x00") {
		return errors.New("expected Orion")
	}
	lock, err := os.OpenFile(runtimeDir+"/orion.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errors.New("another Orion Live session")
	}
	switch os.Args[1] {
	case "check":
		fmt.Println("Orion, switch enabled:", checkMute() == nil)
		return nil
	case "level":
		c, stop := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer stop()
		return capture(c, false, nil, nil, nil)
	case "conversation":
		writeResult("opening")
		err := talk(ctx, 0, true)
		if b, _ := os.ReadFile(runtimeDir + "/orion-state"); strings.TrimSpace(string(b)) == "opening" || strings.TrimSpace(string(b)) == "active" {
			writeResult("stopped")
		}
		return err
	case "talk", "duplex":
		sec := 30
		if s := os.Getenv("ORION_LIVE_SECONDS"); s != "" {
			n, e := strconv.Atoi(s)
			if e != nil || n < 5 || n > 180 {
				return errors.New("expected 5..180 seconds")
			}
			sec = n
		}
		c, stop := context.WithTimeout(ctx, time.Duration(sec+52)*time.Second)
		defer stop()
		return talk(c, time.Duration(sec)*time.Second, os.Args[1] == "duplex")
	default:
		return errors.New("unknown action")
	}
}

func main() {
	syscall.Umask(0077)
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
