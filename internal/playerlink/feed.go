package playerlink

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// A dedicated SSH channel for cards and a fixed login window request. Never carries cookies,
// account identifiers, browser URLs, arbitrary queries or audio.
const accountPath = socket + ".feed"
const maxFeed = 56 << 10

type Card struct {
	Video    string `json:"video"`
	Title    string `json:"title"`
	Channel  string `json:"channel"`
	Age      string `json:"age"`
	Progress int    `json:"progress"`
	Kind     string `json:"kind"`
}
type Feed struct {
	Home   []Card `json:"home"`
	Bell   []Card `json:"bell"`
	BellOK bool   `json:"bell_ok"`
	Error  string `json:"error,omitempty"`
	Opened bool   `json:"opened,omitempty"`
}
type query struct {
	ID    string `json:"id"`
	Scope string `json:"scope"`
	Until int64  `json:"until,omitempty"`
}
type packet struct {
	ID   string `json:"id"`
	Feed Feed   `json:"feed"`
}

func validScope(s string) bool { return s == "home" || s == "bell" || s == "all" }
func (f Feed) valid() bool {
	if f.Opened {
		return f.Error == "" && !f.BellOK && len(f.Home)+len(f.Bell) == 0
	}
	if f.Error != "" {
		return (f.Error == "login" || f.Error == "busy" || f.Error == "empty") && len(f.Home)+len(f.Bell) == 0
	}
	if len(f.Home) > 30 || len(f.Bell) > 30 || (!f.BellOK && len(f.Bell) > 0) {
		return false
	}
	for i, group := range [][]Card{f.Home, f.Bell} {
		for _, v := range group {
			if !videoID.MatchString(v.Video) || v.Progress < -1 || v.Progress > 100 || len(v.Title) == 0 || len(v.Title) > 700 || len(v.Channel) > 400 || len(v.Age) > 210 {
				return false
			}
			if i == 0 && v.Kind != "home" || i == 1 && v.Kind != "upload" && v.Kind != "suggestion" {
				return false
			}
		}
	}
	return true
}

var ErrFeedOffline = errors.New("нет соединения с помощником YouTube")

// An opaque generation invalidates RAM snapshots on account change.
// An explicit unlink also clears the generation. No cards are stored here.
func FeedGeneration() string {
	data, e := os.ReadFile(accountPath + ".generation")
	if e != nil || len(data) != 26 {
		return ""
	}
	return string(data)
}
func FeedRelay(in io.Reader, out io.Writer) error { return feedRelay(accountPath, in, out) }
func feedRelay(path string, in io.Reader, out io.Writer) error {
	l, e := localListener(path)
	if e != nil {
		return e
	}
	defer l.Close()
	generation := rand.Text()
	if e = os.WriteFile(path+".generation", []byte(generation), 0600); e != nil {
		return e
	}
	input := make(chan packet, 1)
	go func() {
		defer l.Close()
		defer close(input)
		scan := bufio.NewScanner(in)
		scan.Buffer(make([]byte, 4096), maxFeed)
		for scan.Scan() {
			if scan.Text() == "unlink" {
				if b, e := os.ReadFile(path + ".generation"); e == nil && string(b) == generation {
					_ = os.Remove(path + ".generation")
				}
				return
			}
			var p packet
			if json.Unmarshal(scan.Bytes(), &p) != nil || len(p.ID) != 26 || !p.Feed.valid() {
				return
			}
			if p.Feed.Opened {
				// A manual login may change the account. Invalidate the old
				// bulletin and positions before acknowledging the window.
				b, err := os.ReadFile(path + ".generation")
				if err != nil || string(b) != generation {
					return
				}
				generation = rand.Text()
				if os.WriteFile(path+".generation", []byte(generation), 0600) != nil {
					return
				}
			}
			select {
			case input <- p:
			case <-time.After(2 * time.Second):
				return
			}
		}
	}()
	if _, e = fmt.Fprintln(out, "ready"); e != nil {
		return e
	}
	for {
		c, e := l.Accept()
		if errors.Is(e, net.ErrClosed) {
			return nil
		}
		if e != nil {
			return e
		}
		e = sendFeed(c, input, out)
		c.Close()
		if e != nil {
			return e
		}
	}
}
func sendFeed(c net.Conn, input <-chan packet, out io.Writer) error {
	_ = c.SetDeadline(time.Now().Add(22 * time.Second))
	var q query
	if json.NewDecoder(io.LimitReader(c, 180)).Decode(&q) != nil || (!validScope(q.Scope) && q.Scope != "sign_in") || len(q.ID) != 26 {
		return nil
	}
	if q.Scope == "sign_in" && (q.Until < time.Now().Unix() || q.Until > time.Now().Unix()+12) {
		return nil
	}
	if e := json.NewEncoder(out).Encode(q); e != nil {
		return e
	}
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	for {
		select {
		case p, ok := <-input:
			if !ok {
				return nil
			}
			if p.ID != q.ID {
				continue
			}
			_ = json.NewEncoder(c).Encode(p)
			return nil
		case <-timer.C:
			return nil
		}
	}
}
func ReadFeed(ctx context.Context, scope string) (Feed, error) {
	if !validScope(scope) {
		return Feed{}, ErrFeedOffline
	}
	return readFeed(ctx, accountPath, scope)
}

// No URL, profile, credentials or message is accepted from a model.
func OpenLogin(ctx context.Context) bool {
	f, e := readFeed(ctx, accountPath, "sign_in")
	return e == nil && f.Opened
}
func readFeed(ctx context.Context, path, scope string) (Feed, error) {
	if !validScope(scope) && scope != "sign_in" {
		return Feed{}, ErrFeedOffline
	}
	d := net.Dialer{Timeout: time.Second}
	c, e := d.DialContext(ctx, "unix", path)
	if e != nil {
		return Feed{}, ErrFeedOffline
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	_ = c.SetDeadline(time.Now().Add(19 * time.Second))
	q := query{ID: rand.Text(), Scope: scope}
	if scope == "sign_in" {
		q.Until = time.Now().Unix() + 10
	}
	if json.NewEncoder(c).Encode(q) != nil {
		return Feed{}, ErrFeedOffline
	}
	var p packet
	if json.NewDecoder(io.LimitReader(c, maxFeed)).Decode(&p) != nil || p.ID != q.ID || !p.Feed.valid() || (p.Feed.Opened && scope != "sign_in") {
		return Feed{}, ErrFeedOffline
	}
	return p.Feed, nil
}
