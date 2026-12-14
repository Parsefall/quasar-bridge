// Package stationaudio streams public music directly from the speaker.
// The model can supply search words, never a stream URL, headers or IDs.
package stationaudio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const api = "https://api.audius.co/v1/tracks/"

var validID = regexp.MustCompile("^[A-Za-z0-9_-]{1,48}$")
var errMedia = errors.New("недоступен открытый поток Audius")
var errSearch = errors.New("поиск Audius сейчас недоступен")

// Refuse private network destinations even on a CDN redirect or DNS change.
func newClient() *http.Client {
	d := &net.Dialer{Timeout: 6 * time.Second}
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			h, p, e := net.SplitHostPort(addr)
			if e != nil || p != "443" {
				return nil, errMedia
			}
			ips, e := net.DefaultResolver.LookupIPAddr(ctx, h)
			if e != nil {
				return nil, errMedia
			}
			for _, ip := range ips {
				if !ip.IP.IsGlobalUnicast() || ip.IP.IsPrivate() || ip.IP.IsLoopback() || ip.IP.IsLinkLocalUnicast() || ip.Zone != "" {
					continue
				}
				conn, e := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), p))
				if e == nil {
					return conn, nil
				}
			}
			return nil, errMedia
		},
		DisableCompression: true, MaxIdleConns: 3, IdleConnTimeout: 25 * time.Second, ResponseHeaderTimeout: 8 * time.Second,
		TLSHandshakeTimeout: 6 * time.Second, MaxResponseHeaderBytes: 32768,
	}, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		u := req.URL
		h := strings.ToLower(u.Hostname())
		if len(via) > 4 || u.Scheme != "https" || u.User != nil || u.Port() != "" ||
			!(h == "api.audius.co" || strings.HasSuffix(h, ".audius.co") || strings.HasSuffix(h, ".r2.cloudflarestorage.com")) {
			return errMedia
		}
		return nil
	}}
}

var client = newClient()

func Audius(ctx context.Context, query string) (*Queue, error) {
	query = strings.TrimSpace(query)
	if query == "" || !utf8.ValidString(query) || utf8.RuneCountInString(query) > 160 || strings.ContainsAny(query, "\r\n\\/") {
		return nil, errSearch
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "GET", api+"search?limit=15&app_name=OrionStation&query="+url.QueryEscape(query), nil)
	if e != nil {
		return nil, errSearch
	}
	res, e := client.Do(req)
	if e != nil {
		return nil, errSearch
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, errSearch
	}
	return parseTracks(io.LimitReader(res.Body, 1024*1024))
}

func parseTracks(r io.Reader) (*Queue, error) {
	var response struct {
		Data []struct {
			ID, Title string
			Duration  int
			User      struct{ Name string }
			Available bool `json:"is_streamable"`
			Private   bool `json:"is_unlisted"`
			Gated     bool `json:"is_stream_gated"`
		}
	}
	if err := json.NewDecoder(r).Decode(&response); err != nil {
		return nil, errSearch
	}
	seen := map[string]bool{}
	var list []Track
	for _, t := range response.Data {
		if !t.Available || t.Private || t.Gated || t.Duration <= 0 || t.Duration > 6*3600 || !validID.MatchString(t.ID) || seen[t.ID] || strings.TrimSpace(t.Title) == "" {
			continue
		}
		seen[t.ID] = true
		list = append(list, Track{t.ID, short(t.Title), short(t.User.Name), t.Duration})
		if len(list) == 15 {
			break
		}
	}
	if len(list) == 0 {
		return nil, errors.New("в Audius нет открытых композиций по этому запросу")
	}
	return newQueue(list, openAudius), nil
}

func short(s string) string { r := []rune(strings.TrimSpace(s)); return string(r[:min(len(r), 160)]) }

func openAudius(ctx context.Context, t Track, offset int64) (io.ReadCloser, error) {
	if !validID.MatchString(t.ID) || offset < 0 {
		return nil, errMedia
	}
	req, e := http.NewRequestWithContext(ctx, "GET", api+t.ID+"/stream?app_name=OrionStation", nil)
	if e != nil {
		return nil, errMedia
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	res, e := client.Do(req)
	if e != nil {
		return nil, errMedia
	}
	mime := strings.ToLower(strings.TrimSpace(strings.SplitN(res.Header.Get("Content-Type"), ";", 2)[0]))
	if (res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent) ||
		(res.StatusCode == 206 && !strings.HasPrefix(res.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", offset))) ||
		(mime != "audio/mpeg" && mime != "audio/mp3" && mime != "application/octet-stream") {
		res.Body.Close()
		return nil, errMedia
	}
	if res.StatusCode == 200 && offset > 0 {
		// No Range support. Do not fetch a whole long recording just to seek.
		if offset > 2<<20 {
			res.Body.Close()
			return nil, errMedia
		}
		if _, e = io.CopyN(io.Discard, res.Body, offset); e != nil {
			res.Body.Close()
			return nil, errMedia
		}
	}
	return res.Body, nil
}
