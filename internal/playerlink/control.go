package playerlink

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"time"
)

// Local control messages use the same SSH channel as the desktop stream.
// They never enter the MP3 byte stream. One request may be pending at a time.
type control struct {
	ID   string `json:"id"`
	Seek string `json:"seek"`
}
type State struct {
	Mode     string  `json:"mode,omitempty"`
	Index    int     `json:"index,omitzero"`
	VK       string  `json:"vk,omitempty"`
	ID       string  `json:"id"`
	Status   string  `json:"status"`
	Video    string  `json:"video,omitempty"`
	Title    string  `json:"title,omitempty"`
	Channel  string  `json:"channel,omitempty"`
	Chapter  string  `json:"chapter,omitempty"`
	Position float64 `json:"position,omitzero"`
	Duration float64 `json:"duration,omitzero"`
}
type pending struct {
	c   net.Conn
	cmd control
}

func localListener(path string) (net.Listener, error) {
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSocket != 0 {
		if c, e := net.DialTimeout("unix", path, time.Second); e == nil {
			c.Close()
			return nil, errors.New("player already connected")
		} else if errors.Is(e, syscall.ECONNREFUSED) {
			if e = os.Remove(path); e != nil {
				return nil, e
			}
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func readControls(ctx context.Context, l net.Listener, commands chan<- pending) {
	for {
		c, e := l.Accept()
		if e != nil {
			return
		}
		_ = c.SetDeadline(time.Now().Add(2400 * time.Millisecond))
		var cmd control
		b, e := bufio.NewReader(io.LimitReader(c, 1536)).ReadBytes('\n')
		if e != nil || json.Unmarshal(b, &cmd, json.RejectUnknownMembers(true)) != nil || !validControl(cmd) {
			c.Close()
			continue
		}
		select {
		case commands <- pending{c, cmd}:
		case <-ctx.Done():
			c.Close()
			return
		}
	}
}
func validControl(cmd control) bool {
	return valid(cmd.ID) && len(cmd.ID) <= 48 && valid(strings.ReplaceAll(cmd.Seek, ":", " "))
}

func Seek(ctx context.Context, text string) string {
	return requestSeek(ctx, socket+".control", text)
}
func requestSeek(ctx context.Context, path, text string) string {
	return requestControl(ctx, path, text).Status
}

func Bookmark(ctx context.Context) State {
	s := requestControl(ctx, socket+".control", "@bookmark")
	if s.Status == "invalid" {
		return Current(ctx)
	}
	return s
}

func Current(ctx context.Context) State {
	return requestControl(ctx, socket+".control", "@state")
}

func requestControl(ctx context.Context, path, text string) State {
	dial := net.Dialer{Timeout: 300 * time.Millisecond}
	c, err := dial.DialContext(ctx, "unix", path)
	if err != nil {
		return State{Status: "offline"}
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	_ = c.SetDeadline(time.Now().Add(2200 * time.Millisecond))
	cmd := control{ID: fmt.Sprint(time.Now().UnixNano()), Seek: text}
	if !validControl(cmd) {
		return State{Status: "invalid"}
	}
	b, _ := json.Marshal(cmd)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return State{Status: "offline"}
	}
	b, err = bufio.NewReader(io.LimitReader(c, 8192)).ReadBytes('\n')
	var r State
	if err != nil || json.Unmarshal(b, &r) != nil || r.ID != cmd.ID {
		return State{Status: "timeout"}
	}
	return r
}
