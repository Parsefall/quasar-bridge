package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"quasarbridge/internal/playerlink"
	"quasarbridge/internal/sound"
	"quasarbridge/internal/stationaudio"
)

var youtubeName = regexp.MustCompile(`(?:^| )(?:youtube|ют[ую]б[аеу]?|ютьюб[аеу]?|ю туб[аеу]?)(?: |$)`)
var feedTopic = regexp.MustCompile(`рекоменд|уведомлен|колокольчик|сводк|подборк|что там|что нов|че нов|чё нов|свеж|вышл|вышед|обновлен|новые видео|новых видео|новинки|что посмотр|что мне посмотреть|главно[йя]|не ?смотрел|не ?просмотр|нового|новеньк`)
var feedReject = regexp.MustCompile(`(?:^| )(?:не (?:открывай|включай|произноси|говори|показывай|читай|открывай|проверяй|надо)|отключи|закрой|удали|выключи|скрой|запрети|убери|отмени|отправь|напиши|подпишись|цитата|переведи|настрой|как (?:включить|отключить|работа[юе]т|сделать)|почему|объясни|будильник|навык)(?: |$)`)

func feedScope(raw string) string {
	s := mediaText(raw)
	if !youtubeName.MatchString(s) || !feedTopic.MatchString(s) || feedReject.MatchString(s) || len(s) > 650 {
		return ""
	}
	b := strings.Contains(s, "колокольчик") || strings.Contains(s, "уведомлен")
	h := strings.Contains(s, "рекоменд") || strings.Contains(s, "главной") || strings.Contains(s, "главная")
	if b && !h {
		return "bell"
	}
	if h && !b {
		return "home"
	}
	return "all"
}

type feedEntry struct {
	Number   int    `json:"number"`
	Source   string `json:"source"`
	Channel  string `json:"channel,omitempty"`
	Title    string `json:"title"`
	Age      string `json:"age,omitempty"`
	Progress *int   `json:"youtube_percent,omitempty"`
	Local    *int   `json:"speaker_percent,omitempty"`
	Watch    string `json:"watch"`
}
type bulletin struct {
	Source string      `json:"scope"`
	Cached bool        `json:"offline_cache"`
	Age    int         `json:"age_minutes"`
	Bell   bool        `json:"bell_available"`
	Items  []feedEntry `json:"videos"`
}
type savedFeed struct {
	data playerlink.Feed
	at   time.Time
}
type youtubeLibrary struct {
	mu         sync.Mutex
	owner      string
	home, both savedFeed
	ids        []string
	chosen     time.Time
}

var library youtubeLibrary

func (l *youtubeLibrary) clear(owner string) {
	l.owner = owner
	l.home = savedFeed{}
	l.both = savedFeed{}
	l.ids = nil
	l.chosen = time.Time{}
}

func (l *youtubeLibrary) report(ctx context.Context, scope string) (bulletin, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	owner := playerlink.FeedGeneration()
	if owner != l.owner {
		l.clear(owner)
	}
	if owner == "" {
		return bulletin{}, errors.New("для сводки подключи YouTube на ПК")
	}
	previous := l.both
	if scope == "home" && l.home.at.After(previous.at) {
		previous = l.home
	}
	offline := false
	if time.Since(previous.at) >= 2*time.Minute {
		data, e := playerlink.ReadFeed(ctx, scope)
		if playerlink.FeedGeneration() != owner {
			return bulletin{}, errors.New("подключение YouTube изменилось")
		}
		if data.Error == "login" {
			l.clear(owner)
			return bulletin{}, errProfileLogin
		}
		if e != nil || data.Error != "" {
			if time.Since(previous.at) > 24*time.Hour {
				return bulletin{}, errors.New("свежей сводки нет, проверь помощник YouTube на компьютере")
			}
			offline = true
		} else {
			previous = savedFeed{data, time.Now()}
			if data.BellOK {
				l.both = previous
			}
			l.home = previous
		}
	}
	if scope == "bell" && !previous.data.BellOK {
		return bulletin{}, errors.New("не удалось проверить колокольчик")
	}
	if ctx.Err() != nil {
		return bulletin{}, ctx.Err()
	}
	result, ids := summarize(previous.data, scope, owner)
	result.Cached = offline
	result.Age = int(time.Since(previous.at).Minutes())
	l.ids = ids
	l.chosen = time.Now()
	return result, nil
}

func summarize(feed playerlink.Feed, scope, owner string) (bulletin, []string) {
	type record struct {
		card  playerlink.Card
		rank  int
		entry feedEntry
	}
	seen := map[string]bool{}
	progress := map[string]int{}
	for _, v := range feed.Home {
		progress[v.Video] = v.Progress
	}
	var rows []record
	add := func(v playerlink.Card) {
		if seen[v.Video] || mediaLabel(v.Title) == "" {
			return
		}
		seen[v.Video] = true
		p, ok := progress[v.Video]
		row := feedEntry{Source: v.Kind, Channel: mediaLabel(v.Channel), Title: mediaLabel(v.Title), Age: mediaLabel(v.Age), Watch: "unknown"}
		watched := -1
		if ok && p >= 0 {
			row.Progress = &p
			watched = p
		}
		if n, ok := stationaudio.LocalProgress(v.Video, owner); ok {
			row.Local = &n
			watched = max(watched, n)
		}
		rank := 1
		if v.Kind == "upload" {
			rank = 0
		}
		switch {
		case watched >= 95:
			row.Watch = "almost_complete"
			rank += 4
		case watched > 0:
			row.Watch = "partial"
		case watched == 0:
			row.Watch = "zero_progress"
		}
		rows = append(rows, record{v, rank, row})
	}
	if scope != "home" && feed.BellOK {
		for _, v := range feed.Bell {
			add(v)
		}
	}
	if scope != "bell" {
		for _, v := range feed.Home {
			add(v)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].rank < rows[j].rank })
	b := bulletin{Source: scope, Bell: scope != "home" && feed.BellOK, Items: []feedEntry{}}
	var ids []string
	// Stay below the MCP response bound, including titles and JSON escaping.
	remaining := 11400
	for _, r := range rows {
		if len(ids) >= 28 {
			break
		}
		r.entry.Number = len(ids) + 1
		// The text result is a JSON string inside the MCP envelope.
		raw, _ := json.Marshal(r.entry)
		quoted, _ := json.Marshal(string(raw))
		remaining -= utf8.RuneCount(quoted) + 1
		if remaining < 0 {
			break
		}
		b.Items = append(b.Items, r.entry)
		ids = append(ids, r.card.Video)
	}
	return b, ids
}

// Recognize a literal choice even if the chat window no longer contains
// the previous answer. This supplies a hint, never a playback action.
var feedChoice = regexp.MustCompile(`^(?:алиса )?(?:(?:включи|вруби|давай|поставь|запусти|воспроизведи) )?(?:(?:ролик|видео|вариант|под) )?(?:номер(?:ом)? )?(?:([1-9][0-9]?)|([а-яё]+))(?: (?:ролик|видео|вариант))?(?: из (?:сводки|списка|подборки|уведомлений|рекомендаций))?(?: на (?:ютубе|youtube))?$`)
var spokenChoices = map[string]int{
	"один": 1, "первый": 1, "первое": 1, "два": 2, "второй": 2, "второе": 2, "три": 3, "третий": 3, "третье": 3, "четыре": 4, "четвертый": 4, "четвертое": 4, "пять": 5, "пятый": 5, "пятое": 5, "шесть": 6, "шестой": 6, "шестое": 6, "семь": 7, "седьмой": 7, "седьмое": 7, "восемь": 8, "восьмой": 8, "восьмое": 8, "девять": 9, "девятый": 9, "девятое": 9, "десять": 10, "десятый": 10, "десятое": 10,
}

func spokenChoice(original string) int {
	m := feedChoice.FindStringSubmatch(strings.ReplaceAll(mediaText(original), "ё", "е"))
	if m == nil {
		return 0
	}
	if n, err := strconv.Atoi(m[1]); err == nil {
		return n
	}
	return spokenChoices[m[2]]
}
func (l *youtubeLibrary) hint(original string) string {
	n := spokenChoice(original)
	if n == 0 {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if n > len(l.ids) || l.owner == "" || time.Since(l.chosen) > 15*time.Minute || l.owner != playerlink.FeedGeneration() {
		return ""
	}
	return "@" + strconv.Itoa(n)
}

var refQuery = regexp.MustCompile(`^@([1-9][0-9]?)$`)
var chooseVideo = regexp.MustCompile(`(?:^| )(?:включи|поставь|запусти|давай|вруби|воспроизведи|перв[а-яё]*|втор[а-яё]*|трет[а-яё]*|четв[её]рт[а-яё]*|пят[а-яё]*|номер|[1-9][0-9]?)(?: |$)`)

func (l *youtubeLibrary) selectID(original, query string) (string, error) {
	if !refQuery.MatchString(query) || (!chooseVideo.MatchString(original) && spokenChoice(original) == 0) || ytForbidden.MatchString(original) || feedReject.MatchString(original) || mixedAction.MatchString(original) || youtubeQuestion.MatchString(original) {
		return "", errors.New("уточни какой ролик из сводки включить")
	}
	var i int
	if _, e := fmt.Sscanf(query, "@%d", &i); e != nil {
		return "", e
	}
	if n := spokenChoice(original); n != 0 && i != n {
		return "", errors.New("номер ролика не совпадает с запросом")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.owner == "" || l.owner != playerlink.FeedGeneration() || time.Since(l.chosen) > 15*time.Minute || i < 1 || i > len(l.ids) {
		return "", errors.New("запроси свежую сводку и назови номер")
	}
	return l.ids[i-1], nil
}
func feedRequest(ctx context.Context, original string) (any, error) {
	scope := feedScope(original)
	if scope == "" || !sound.HasPlayer(ctx) || sound.Simulated(ctx) {
		return nil, errors.New("для личной сводки нужен явный вопрос на колонке о новинках YouTube")
	}
	b, err := library.report(ctx, scope)
	if errors.Is(err, errProfileLogin) {
		return "confirmation_required", nil
	}
	return b, err
}
