// Package playerlink relays YouTube and VK Music requests over the
// operator's existing SSH connection. No TCP listener or saved search log.
package playerlink

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const socket = "/data/opt/quasar-bridge/youtube.sock"

type Request struct {
	Mode       string   `json:"mode,omitempty"`
	Index      int      `json:"index,omitzero"`
	VK         string   `json:"vk,omitempty"`
	CloseVideo string   `json:"close_video,omitempty"`
	Query      string   `json:"query,omitempty"`
	Video      string   `json:"video,omitempty"`
	Position   *float64 `json:"position,omitempty"`
}

var videoID = regexp.MustCompile("^[a-zA-Z0-9_-]{11}$")

func (r Request) valid() bool {
	if r.VK == "" && (r.Mode != "" || r.Index != 0) {
		return false
	}
	if r.VK != "" {
		switch r.Mode {
		case "", "track", "search", "album", "library", "library_album":
		default:
			return false
		}
		if r.Index < 0 || r.Index > 100000 || r.Video == "" && r.Index != 0 {
			return false
		}
		if !valid(r.VK) || r.Query != "" || r.CloseVideo != "" {
			return false
		}
		if r.Video == "" {
			return r.Position == nil
		}
	}
	if r.CloseVideo != "" {
		return videoID.MatchString(r.CloseVideo) && r.Video == "" && r.Query == "" && r.Position == nil
	}
	if r.Video == "" {
		return r.Position == nil && valid(r.Query)
	}
	return r.Query == "" && videoID.MatchString(r.Video) && r.Position != nil && *r.Position >= 0 && *r.Position < 604800
}
func (s State) CanResume() bool {
	return (s.Status == "playing" || s.Status == "buffering") && s.Position < s.Duration && (Request{Mode: s.Mode, Index: s.Index, VK: s.VK, Video: s.Video, Position: &s.Position}).valid()
}

// ClosePaused addresses only the idle tab that matches this bookmark.
func ClosePaused(video string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	c, err := openRequest(ctx, socket, Request{CloseVideo: video})
	if err != nil {
		return err
	}
	return c.Close()
}

func Resume(ctx context.Context, state State) (net.Conn, error) {
	if !state.CanResume() {
		return nil, errors.New("нет позиции для продолжения")
	}
	return openRequest(ctx, socket, Request{Mode: state.Mode, Index: state.Index, VK: state.VK, Video: state.Video, Position: &state.Position})
}

func valid(q string) bool {
	return strings.TrimSpace(q) != "" && utf8.ValidString(q) && utf8.RuneCountInString(q) <= 160 && !strings.ContainsAny(q, "/:\\") && strings.IndexFunc(q, unicode.IsControl) < 0
}

func PlayVK(ctx context.Context, query, mode string) (net.Conn, error) {
	if !valid(query) {
		return nil, errors.New("уточни название для VK Музыки")
	}
	c, err := openRequest(ctx, socket, Request{Mode: mode, VK: query})
	if err != nil {
		return nil, errors.New("не удалось открыть трек VK Музыки на ПК")
	}
	return c, nil
}
func Play(ctx context.Context, query string) (net.Conn, error) { return play(ctx, socket, query) }
func play(ctx context.Context, path, query string) (net.Conn, error) {
	return openRequest(ctx, path, Request{Query: query})
}
func openRequest(ctx context.Context, path string, req Request) (net.Conn, error) {
	if !req.valid() {
		return nil, errors.New("назови композицию для поиска на YouTube")
	}
	d := net.Dialer{Timeout: time.Second}
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, errors.New("проигрыватель на ПК не подключён")
	}

	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	_ = c.SetDeadline(time.Now().Add(21 * time.Second))
	b, err := json.Marshal(req)
	if err != nil {
		c.Close()
		return nil, err
	}
	if _, err = c.Write(append(b, '\n')); err == nil {
		status, err := bufio.NewReader(c).ReadString('\n')
		expected := "opened\n"
		if req.CloseVideo != "" {
			expected = "closed\n"
		}
		if err == nil && status == expected {
			c.SetDeadline(time.Time{})
			return c, nil
		}
	}
	c.Close()
	return nil, errors.New("ПК не подтвердил открытие плеера")
}

// Relay exits on EOF, including when the SSH client is closed. The parent
// directory is root-only. Only the selected browser's encoded audio and status cross this channel.
func Relay(in io.Reader, out io.Writer) error { return relay(socket, in, out) }
func relay(path string, in io.Reader, out io.Writer) error {
	l, err := localListener(path)
	if err != nil {
		return err
	}
	defer l.Close()
	input := make(chan string, 32)
	go func() {
		defer l.Close()
		defer close(input)
		scan := bufio.NewScanner(in)
		for scan.Scan() {
			select {
			case input <- scan.Text():
			case <-time.After(4 * time.Second):
				return
			}
		}
	}()
	if _, err = fmt.Fprintln(out, "ready"); err != nil {
		return err
	}
	for {
		c, err := l.Accept()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			return err
		}
		err = serve(c, input, out)
		c.Close()
		if err != nil {
			return err
		}
	}
}

func serve(c net.Conn, input <-chan string, out io.Writer) error {
	_ = c.SetDeadline(time.Now().Add(21 * time.Second))
	b, err := bufio.NewReader(io.LimitReader(c, 2048)).ReadBytes('\n')
	var req Request
	if err != nil || json.Unmarshal(b, &req, json.RejectUnknownMembers(true)) != nil || !req.valid() {
		return nil
	}
	b, _ = json.Marshal(req)
	if _, err = out.Write(append(b, '\n')); err != nil {
		return err
	}
	select {
	case status, ok := <-input:
		if ok && req.CloseVideo != "" && status == "closed" {
			_, _ = io.WriteString(c, "closed\n")
			return nil
		}
		if ok && status == "opened" && req.CloseVideo == "" {
			if _, err := io.WriteString(c, "opened\n"); err != nil {
				return nil
			}
			return stream(c, input, out, socket+".control")
		} else {
			_, _ = io.WriteString(c, "failed\n")
		}
		return nil
	case <-time.After(20 * time.Second):
		return errors.New("player timed out")
	}
}

// Send audio only while the local speaker player is consuming this request.
// Stop is explicit so that packets never spill into a subsequent request.
func stream(c net.Conn, input <-chan string, out io.Writer, controlPath string) error {
	var ack [1]byte
	if _, err := io.ReadFull(c, ack[:]); err != nil || ack[0] != 'S' {
		_, err = fmt.Fprintln(out, `{"stop":true}`)
		return err
	}
	if _, err := fmt.Fprintln(out, `{"capture":true}`); err != nil {
		return err
	}
	controls := make(chan pending)
	var wait *pending
	l, err := localListener(controlPath)
	if err == nil {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		defer l.Close()
		go readControls(ctx, l, controls)
	}
	defer func() {
		if wait != nil {
			wait.c.Close()
		}
	}()
	sentStop := false
	defer func() {
		if !sentStop {
			fmt.Fprintln(out, `{"stop":true}`)
		}
	}()
	for {
		select {
		case ctrl := <-controls:
			if wait != nil {
				wait.c.Close()
			}
			wait = &ctrl
			b, _ := json.Marshal(ctrl.cmd)
			if _, err := out.Write(append(b, '\n')); err != nil {
				return err
			}
		case msg, ok := <-input:
			if !ok || msg == "end" {
				return nil
			}
			if raw, ok := strings.CutPrefix(msg, "result "); ok {
				var status State
				if wait != nil && len(raw) < 8192 && json.Unmarshal([]byte(raw), &status) == nil && status.ID == wait.cmd.ID {
					_, _ = fmt.Fprintln(wait.c, raw)
					wait.c.Close()
					wait = nil
				}
				continue
			}
			if !strings.HasPrefix(msg, "audio ") {
				return errors.New("invalid audio response")
			}
			data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(msg, "audio "))
			if err != nil || len(data) > 16384 {
				return errors.New("bad audio packet")
			}
			c.SetWriteDeadline(time.Now().Add(4 * time.Second))
			if _, err = c.Write(data); err != nil {
				if _, err = fmt.Fprintln(out, `{"stop":true}`); err != nil {
					return err
				}
				sentStop = true
				// Drain in-flight packets before accepting any new control messages.
				return drainAudio(input)
			}
		case <-time.After(18 * time.Second):
			// A slow tab must not kill the paired SSH helper. End this stream,
			// wait for its terminal marker and leave the listener available.
			if _, err := fmt.Fprintln(out, `{"stop":true}`); err != nil {
				return err
			}
			sentStop = true
			return drainAudio(input)
		}
	}
}

func drainAudio(input <-chan string) error {
	timeout := time.NewTimer(12 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case line, ok := <-input:
			if !ok || line == "end" {
				return nil
			}
		case <-timeout.C:
			return errors.New("lost desktop")
		}
	}
}
