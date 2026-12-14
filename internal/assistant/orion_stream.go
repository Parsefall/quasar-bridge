package assistant

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"quasarbridge/internal/playerlink"
	"quasarbridge/internal/reply"
	"quasarbridge/internal/sound"
	"quasarbridge/internal/stationaudio"
)

// One unguessable short-lived ticket per speaker. Only the firmware player
// on this same device can consume the stream. URLs never come from the model.
type streamTicket struct {
	queue   *stationaudio.Queue
	vk      bool
	started time.Time
	path    string
	track   string
	station *station
	pc      net.Conn
	active  bool
	timer   *time.Timer
	cancel  context.CancelFunc
}
type mediaStreams struct {
	closePaused  func(string) error
	pauseMu      sync.Mutex
	mu           sync.Mutex
	current      *streamTicket
	paused       *bookmark
	generation   uint64
	guardedUntil time.Time
}

var localStreams = mediaStreams{closePaused: playerlink.ClosePaused}

const streamPrefix = "/orion-media/"

func RegisterMedia(mux *http.ServeMux, servers []MCPServerConfig) {
	for _, c := range servers {
		if !c.Disabled && c.transport() == "orion_media" {
			mux.Handle(streamPrefix, &localStreams)
			return
		}
	}
}

// The cloud may offer its own next song when a local MP3 stream ends.
// Keep ownership across the HTTP teardown race and clear it immediately
// on an explicit native music request.
func OwnsPlayback() bool {
	localStreams.mu.Lock()
	defer localStreams.mu.Unlock()
	return localStreams.current != nil || localStreams.paused != nil || time.Now().Before(localStreams.guardedUntil)
}

// Release the desktop process and radio bandwidth even on a firmware stop.
func StopMedia() {
	localStreams.mu.Lock()
	saved := localStreams.paused
	localStreams.generation++
	localStreams.paused = nil
	localStreams.closeLocked()
	localStreams.guardedUntil = time.Time{}
	localStreams.mu.Unlock()
	localStreams.release(saved)
}
func (m *mediaStreams) closeLocked() {
	t := m.current
	if t == nil {
		return
	}

	m.current = nil
	if t.timer != nil {
		t.timer.Stop()
	}
	if t.cancel != nil {
		t.cancel()
	}
	if t.pc != nil {
		t.pc.Close()
	}
}
func (m *mediaStreams) retire(t *streamTicket) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current == t {
		if t.active {
			m.guardedUntil = time.Now().Add(25 * time.Second)
		}
		m.closeLocked()
	}
}
func (m *mediaStreams) start(ctx context.Context, s *station, q string) error {
	return m.open(ctx, s, q, nil, "")
}
func (m *mediaStreams) open(ctx context.Context, s *station, q string, saved *bookmark, mode string) error {
	return m.openSource(ctx, s, q, saved, mode, nil)
}
func (m *mediaStreams) openSource(ctx context.Context, s *station, q string, saved *bookmark, mode string, queue *stationaudio.Queue) error {
	if saved != nil {
		queue = saved.queue
	}
	vk := mode != "" || saved != nil && saved.state.VK != ""
	if !sound.HasPlayer(ctx) || ctx.Err() != nil {
		return errors.New("требуется активный запрос с колонки")
	}
	title := "YouTube"
	if queue != nil {
		title = "Audius"
		if queue.Video() {
			title = "YouTube"
		}
	}
	if vk {
		title = "VK Музыка"
	}
	if s != nil {
		title = s.Name
	}
	r := sound.Request{Title: title, StreamID: sound.NewStreamID()}
	if sound.Simulated(ctx) {
		if s == nil {
			return nil
		}
		r.URL = s.url
		return sound.Play(ctx, r)
	}
	t := &streamTicket{vk: vk, queue: queue, station: s, path: streamPrefix + rand.Text() + ".mp3"}
	m.mu.Lock()
	if saved != nil && (m.paused != saved || m.current != nil) {
		m.mu.Unlock()
		return errors.New("уже сменился источник")
	}
	m.generation++
	generation := m.generation
	if s == nil && queue == nil && m.current != nil && m.current.pc != nil {
		m.closeLocked()
	}
	m.mu.Unlock()
	if s == nil && queue == nil {
		var err error
		if !vk {
			return errors.New("YouTube воспроизводится только на Станции")
		}
		if saved != nil {
			t.pc, err = playerlink.Resume(ctx, saved.state)
		} else {
			t.pc, err = playerlink.PlayVK(ctx, q, mode)
		}
		if err != nil {
			return err
		}
	}
	m.mu.Lock()
	if generation != m.generation || ctx.Err() != nil {
		m.mu.Unlock()
		if t.pc != nil {
			t.pc.Close()
		}
		return errors.New("запрос отменён")
	}
	m.closeLocked()
	old := m.paused
	if saved == nil {
		m.paused = nil
	}
	m.guardedUntil = time.Time{}
	m.current = t
	t.timer = time.AfterFunc(11*time.Second, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.current == t && !t.active {
			slog.Warn("orion_stream_unclaimed")
			m.closeLocked()
		}
	})
	m.mu.Unlock()
	if (s != nil || queue != nil) && saved == nil {
		m.release(old)
	}
	r.URL = "http://127.0.0.1:8443" + t.path
	if err := sound.Play(ctx, r); err != nil {
		m.retire(t)
		return err
	}
	return nil
}

func (m *mediaStreams) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if !net.ParseIP(host).IsLoopback() || (r.Method != "GET" && r.Method != "HEAD") {
		http.NotFound(w, r)
		return
	}
	m.mu.Lock()
	t := m.current
	if t == nil || r.URL.Path != t.path || t.active {
		m.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Accept-Ranges", "none")
	if r.Method == "HEAD" {
		m.mu.Unlock()
		return
	}
	t.active = true
	t.started = time.Now()
	m.paused = nil
	t.timer.Stop()
	ctx, cancel := context.WithCancel(r.Context())
	t.cancel = cancel
	m.mu.Unlock()
	defer m.retire(t)

	started := false
	err := m.withSource(ctx, t, func(src io.Reader) error {
		started = true
		slog.Info("orion_stream_started", "desktop", t.pc != nil)
		w.WriteHeader(200)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		n, _ := io.Copy(mediaSink{ResponseWriter: w, ctx: ctx}, src)
		slog.Info("orion_stream_closed", "bytes", n)
		return nil
	})
	if err != nil && !started {
		http.Error(w, err.Error(), 502)
	}
}

// A Live chat has no firmware audio directive to attach. Claim the same
// single-use stream under the same lock, preserving stop, pause and metadata.
func PlayLiveTicket(parent context.Context, request sound.Request, play func(context.Context, io.Reader) error) error {
	return localStreams.playLiveTicket(parent, request, play)
}

func (m *mediaStreams) playLiveTicket(parent context.Context, request sound.Request, play func(context.Context, io.Reader) error) error {
	m.mu.Lock()
	t := m.current
	if parent.Err() != nil || t == nil || t.active || request.URL != "http://127.0.0.1:8443"+t.path {
		m.mu.Unlock()
		return errors.New("expired live ticket")
	}
	t.active = true
	t.started = time.Now()
	m.paused = nil
	t.timer.Stop()
	ctx, cancel := context.WithCancel(parent)
	t.cancel = cancel
	m.mu.Unlock()
	defer m.retire(t)
	defer cancel()
	return m.withSource(ctx, t, func(r io.Reader) error { return play(ctx, r) })
}

func (m *mediaStreams) withSource(ctx context.Context, t *streamTicket, consume func(io.Reader) error) error {
	if t.queue != nil {
		return t.queue.Stream(ctx, consume)
	}
	var src io.Reader
	if t.pc != nil {
		stop := context.AfterFunc(ctx, func() { t.pc.Close() })
		defer stop()
		if _, err := t.pc.Write([]byte("S")); err != nil {
			return errors.New("player disconnected")
		}
		src = t.pc
	} else {
		req, err := http.NewRequestWithContext(ctx, "GET", t.station.url, nil)
		if err != nil {
			return errors.New("invalid source")
		}
		req.Header.Set("Icy-MetaData", "1")
		client := http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 7 * time.Second, TLSHandshakeTimeout: 5 * time.Second, DisableKeepAlives: true, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Do(req)
		if err != nil {
			slog.Warn("orion_radio_network")
			return errors.New("radio unavailable")
		}
		defer res.Body.Close()
		if res.StatusCode != 200 || !strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "audio/mpeg") {
			slog.Warn("orion_radio_format", "status", res.StatusCode)
			return errors.New("not MP3")
		}
		src = res.Body
		if header := res.Header.Get("Icy-Metaint"); header != "" && header != "0" {
			reader, err := newRadioReader(res.Body, header, func(track string) {
				m.mu.Lock()
				t.track = track
				m.mu.Unlock()
			})
			if err != nil {
				return errors.New("invalid metadata")
			}
			src = reader
		}
	}

	return consume(src)
}

var seekSubject = regexp.MustCompile(`(?:раунд|куплет|припев|выступлени|участник|интро|заставк|вступлени|глав[аеуы]|эпизод|песн[ию]|музык[иу]|начал|баттл|судейств|интервью|минут|секунд|час[а-я]*|[0-9]:[0-9]|хайлайт|самое интересное)`)

// A named battle is a new video, not a request to jump to round one.
var namedBattle = regexp.MustCompile(`^(?:включи|поставь|запусти|вруби) (?:мне )?(?:[а-яё0-9]+ )?батт?л .+`)

var seekPattern = regexp.MustCompile(`^(?:перемотай|отмотай|промотай|перемотка|мотай|прокрути|перемести|перемотать|перейди (?:на|к)|переключи(?:сь)? на|пропусти заставку|начни сначала|верни(?:сь)? (?:на|к)|начни (?:с|сначала)|(?:включи|поставь|повтори|пропусти) (?:[а-яё0-9]+ )?(?:раунд|куплет|глав|вступлени|интро|припев|баттл|судейство|интервью|выступлени)|(?:перв[а-я]+|втор[а-я]+|трет[а-я]+|следующ[а-я]+|предыдущ[а-я]+|этот|текущ[а-я]+|[0-9]+) (?:раунд|куплет|глава|припев|выступление)|(?:на |к )?начал[оу] (?:раунда|куплета|музыки|песни|баттла|главы)|(?:назад|впер[её]д) (?:на )?(?:[0-9а-яё]+ ){0,2}(?:секунд[а-я]*|минут[а-я]*))`)

func mediaSeekText(raw string) string {
	text := strings.TrimPrefix(mediaText(raw), "алиса ")
	text = strings.TrimPrefix(text, "пожалуйста ")
	if namedBattle.MatchString(text) || !seekSubject.MatchString(text) || len(text) > 300 || !seekPattern.MatchString(text) || strings.Contains(text, " не ") || strings.ContainsAny(text, ";/") {
		return ""
	}
	return text
}

// Only the final voice recognition of this speaker can operate its active
// stream. Seek instructions are parsed locally.
func SeekMedia(ctx context.Context, raw string) (string, bool) {
	text := mediaSeekText(raw)
	if text == "" {
		return "", false
	}
	localStreams.mu.Lock()
	t := localStreams.current
	active := t != nil && t.pc != nil && t.active
	localStreams.mu.Unlock()
	if t != nil && t.queue != nil {
		if t.queue.Video() {
			return seekResponse(ctx, t.queue.Seek(ctx, text))
		}
		if strings.Contains(text, "сначала") || strings.Contains(text, "на начало трека") {
			t.queue.Command("restart")
			return playerMoved(ctx)
		}
		return "Для этого источника пока доступно только начало трека.", true
	}
	if !active {
		return "", false
	}
	return doSeek(ctx, text)
}
func playerMoved(ctx context.Context) (string, bool) {
	reply.MarkPlayerAck(ctx)
	return "Готово.", true
}

func doSeek(ctx context.Context, text string) (string, bool) {
	return seekResponse(ctx, playerlink.Seek(ctx, text))
}
func seekResponse(ctx context.Context, result string) (string, bool) {
	switch result {
	case "moved":
		return playerMoved(ctx)
	case "end":
		return "Дальше нет подходящей отметки.", true
	case "missing":
		return "Для этого места нет метки. Назови время или скажи, на сколько перемотать.", true
	case "invalid":
		return "Уточни время, номер раунда или главу.", true
	case "range":
		return "Это за пределами ролика.", true
	default:
		return "Плеер не подтвердил перемотку.", true
	}
}

// A paused firmware player can retain its socket without consuming data.
// Bound each write, so cancellation also releases a blocked desktop stream.
type mediaSink struct {
	http.ResponseWriter
	ctx context.Context
}

func (w mediaSink) Write(b []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	ctl := http.NewResponseController(w.ResponseWriter)
	_ = ctl.SetWriteDeadline(time.Now().Add(8 * time.Second))
	n, err := w.ResponseWriter.Write(b)
	if err == nil {
		if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
			flusher.Flush()
		}
	}
	return n, err
}
