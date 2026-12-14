package stationaudio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Only the isolated public resolver produces these records. The signed
// address stays in process memory and is never published in state or logs.
type video struct {
	Failure                      string
	ID, Title, Artist, Kind, URL string
	IDs                          []string
	Duration                     int
	Marks                        []mark
	Skips                        [][2]float64
	Highlights                   []float64
	created                      time.Time
	size                         int64
}
type mark struct {
	Start float64
	Title string
}

func (m *mark) UnmarshalJSON(b []byte) error {
	pair := [2]any{&m.Start, &m.Title}
	return json.Unmarshal(b, &pair)
}
func (m mark) MarshalJSON() ([]byte, error) { return json.Marshal([2]any{m.Start, m.Title}) }

var ErrConfirmation = errors.New("YouTube требует подтверждения входа")

var videoID = regexp.MustCompile("^[A-Za-z0-9_-]{11}$")
var errVideo = errors.New("открытый аудиопоток YouTube недоступен")
var videoClient = func() *http.Client {
	c := newClient()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}()

func validStream(s string) bool {
	u, e := url.Parse(s)
	return e == nil && len(s) <= 16384 && u.User == nil && u.Scheme == "https" && u.Port() == "" && strings.HasSuffix(strings.ToLower(u.Hostname()), ".googlevideo.com") && u.Path == "/videoplayback"
}
func (v *video) request(ctx context.Context, start, end int64) (*http.Response, error) {
	if !validStream(v.URL) || start < 0 || end < start {
		return nil, errVideo
	}
	req, e := http.NewRequestWithContext(ctx, "GET", v.URL, nil)
	if e != nil {
		return nil, errVideo
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	res, e := videoClient.Do(req)
	if e != nil {
		return nil, errVideo
	}
	ct := strings.TrimSpace(strings.SplitN(res.Header.Get("Content-Type"), ";", 2)[0])
	if res.StatusCode != 206 || (ct != "audio/webm" && ct != "audio/mp4") || !strings.HasPrefix(res.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", start)) {
		res.Body.Close()
		return nil, errVideo
	}
	return res, nil
}
func resolveVideo(ctx context.Context, query, id string) (*video, error) {
	session, e := readSession(sessionPath)
	if e != nil {
		return nil, e
	}
	defer clear(session)
	return resolveWithSession(ctx, query, id, session)
}
func resolveWithSession(ctx context.Context, query, id string, session []byte) (*video, error) {
	if id != "" && !videoID.MatchString(id) {
		return nil, errVideo
	}
	c, cancel := context.WithTimeout(ctx, 21*time.Second)
	defer cancel()
	var v video
	input := map[string]string{"query": query, "id": id}
	if len(session) > 0 {
		input["session"] = string(session)
	}
	if e := workerJSON(c, input, &v); e != nil {
		return nil, errVideo
	}
	if v.Failure == "login" {
		return nil, ErrConfirmation
	}
	if ctx.Err() != nil || v.Failure != "" || !videoID.MatchString(v.ID) || id != "" && id != v.ID || v.Duration < 1 || v.Duration > 21600 || len(v.IDs) > 6 || (v.Kind != "webm" && v.Kind != "m4a") || !validStream(v.URL) {
		return nil, errVideo
	}
	r, e := v.request(c, 0, 4095)
	if e != nil {
		return nil, errVideo
	}
	defer r.Body.Close()
	if _, err := fmt.Sscanf(r.Header.Get("Content-Range"), "bytes 0-4095/%d", &v.size); err != nil || v.size < 4096 || v.size > 2<<30 {
		return nil, errVideo
	}
	var h [8]byte
	if _, e = io.ReadFull(r.Body, h[:]); e != nil || v.Kind == "webm" && string(h[:4]) != "\x1a\x45\xdf\xa3" || v.Kind == "m4a" && string(h[4:]) != "ftyp" {
		return nil, errVideo
	}
	v.created = time.Now()
	return &v, nil
}
func (v *video) track() Track { return Track{v.ID, short(v.Title), short(v.Artist), v.Duration} }
func YouTube(ctx context.Context, query string) (*Queue, error) {
	return youtube(ctx, query, "")
}

// YouTubeID is called only with an exact ID kept by the private feed.
func YouTubeID(ctx context.Context, id string) (*Queue, error) {
	if !videoID.MatchString(id) {
		return nil, errVideo
	}
	return youtube(ctx, "", id)
}
func youtube(ctx context.Context, query, id string) (*Queue, error) {
	v, e := resolveVideo(ctx, query, id)
	if e != nil {
		return nil, e
	}
	list := []Track{v.track()}
	for _, id := range v.IDs {
		if id != v.ID && videoID.MatchString(id) {
			list = append(list, Track{ID: id})
		}
	}
	q := newQueue(list, nil)
	q.video = true
	q.meta = v
	return q, nil
}
func (q *Queue) Video() bool { return q.video }
func (q *Queue) Chapter() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	var title string
	if q.meta != nil && q.meta.ID == q.current().ID {
		for _, m := range q.meta.Marks {
			if m.Start <= q.elapsed.Seconds() {
				title = m.Title
			}
		}
	}
	return title
}
func (q *Queue) Seek(ctx context.Context, text string) string {
	q.mu.Lock()
	v, at, g, id := q.meta, q.elapsed.Seconds(), q.generation, q.current().ID
	q.mu.Unlock()
	if v == nil || v.ID != id {
		return "missing"
	}
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var result struct {
		Action string
		At     float64
	}
	err := workerJSON(c, map[string]any{"op": "seek", "duration": v.Duration, "marks": v.Marks, "skips": v.Skips, "highlights": v.Highlights, "text": text, "at": at}, &result)
	if err != nil {
		return "invalid"
	}
	if result.Action != "moved" {
		return result.Action
	}
	if result.At < 0 || result.At >= float64(v.Duration) {
		return "range"
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if g != q.generation || v != q.meta || id != q.current().ID {
		return "missing"
	}
	q.jump(result.At)
	return "moved"
}
func (q *Queue) jump(seconds float64) {
	q.offset = 0
	q.elapsed = time.Duration(seconds * float64(time.Second))
	q.generation++
	if q.cancel != nil {
		q.cancel()
	}
}
func (v *video) after(at float64) float64 {
	for _, s := range v.Skips {
		if s[0] <= at && at < s[1]-.04 && s[1] <= float64(v.Duration)+1 {
			at = s[1]
		}
	}
	return at
}
func (q *Queue) openVideo(ctx context.Context, track Track, g uint64) (io.ReadCloser, error) {
	q.mu.Lock()
	v := q.meta
	q.mu.Unlock()
	if v == nil || v.ID != track.ID || time.Since(v.created) > 45*time.Minute {
		var e error
		v, e = resolveVideo(ctx, "", track.ID)
		if e != nil {
			return nil, e
		}
	}
	q.mu.Lock()
	if g != q.generation || ctx.Err() != nil {
		q.mu.Unlock()
		return nil, context.Canceled
	}
	q.meta = v
	q.list[q.order[q.index]] = v.track()
	at := v.after(q.elapsed.Seconds())
	q.elapsed = time.Duration(at * float64(time.Second))
	q.mu.Unlock()
	if at >= float64(v.Duration) {
		return nil, io.EOF
	}
	return convertVideo(ctx, v, at)
}
