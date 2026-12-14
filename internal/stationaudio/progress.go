package stationaudio

import (
	"sync"
	"time"
)

// Local listening is distinct from YouTube watch history. No account
// cookies or API writes. Only matching IDs can be queried by the bridge.
type listening struct {
	percent int
	at      time.Time
}

var played struct {
	sync.Mutex
	owner  string
	videos map[string]listening
}

func (q *Queue) Bind(owner string) { q.mu.Lock(); q.owner = owner; q.mu.Unlock() }
func remember(owner, id string, p int) {
	if owner == "" || p < 1 {
		return
	}
	played.Lock()
	defer played.Unlock()
	if played.owner != owner {
		played.owner = owner
		played.videos = map[string]listening{}
	}
	if len(played.videos) >= 128 {
		if _, found := played.videos[id]; !found {
			var key string
			for k, v := range played.videos {
				if key == "" || v.at.Before(played.videos[key].at) {
					key = k
				}
			}
			delete(played.videos, key)
		}
	}
	played.videos[id] = listening{p, time.Now()}
}
func LocalProgress(id, owner string) (int, bool) {
	played.Lock()
	defer played.Unlock()
	v, ok := played.videos[id]
	return v.percent, owner != "" && played.owner == owner && ok && time.Since(v.at) < 7*24*time.Hour
}
