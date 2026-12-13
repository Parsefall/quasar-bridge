package assistant

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode"

	"quasarbridge/internal/playback"
	"quasarbridge/internal/playerlink"
	"quasarbridge/internal/sound"
)

// A bookmark belongs solely to the current in-memory session. VK needs
// the original search to reopen a cold tab. The player supplies the position.
type bookmark struct {
	station *station
	state   playerlink.State
}

func (m *mediaStreams) release(b *bookmark) error {
	if b != nil && b.station == nil && b.state.CanResume() && m.closePaused != nil {
		return m.closePaused(b.state.Video)
	}
	return nil
}

type playbackInfo struct {
	Source   string   `json:"source"`
	Status   string   `json:"status"`
	Title    string   `json:"title,omitempty"`
	Subtitle string   `json:"subtitle,omitempty"`
	Channel  string   `json:"channel,omitempty"`
	Chapter  string   `json:"chapter,omitempty"`
	Position *float64 `json:"position_seconds,omitempty"`
	Duration float64  `json:"duration_seconds,omitzero"`
}

var linkInLabel = regexp.MustCompile(`(?i)(?:https?://|www\.)\S+`)

func mediaLabel(s string) string {
	s = linkInLabel.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || strings.ContainsRune("<>[]{}|", r) {
			return ' '
		}
		return r
	}, s)
	runes := []rune(strings.Join(strings.Fields(s), " "))
	return string(runes[:min(len(runes), 160)])
}

func browserSource(vk bool) string {
	if vk {
		return "vk_music"
	}
	return "youtube"
}
func browserInfo(s playerlink.State, paused bool) playbackInfo {
	p := playbackInfo{Source: browserSource(s.VK != ""), Status: "unknown"}
	if !s.CanResume() {
		return p
	}
	p.Status = s.Status
	if paused {
		p.Status = "paused"
	}
	p.Title = mediaLabel(s.Title)
	p.Channel = mediaLabel(s.Channel)
	p.Chapter = mediaLabel(s.Chapter)
	p.Position = &s.Position
	p.Duration = s.Duration
	return p
}

func (m *mediaStreams) snapshot(ctx context.Context) playbackInfo {
	m.mu.Lock()
	t, b := m.current, m.paused
	if t == nil {
		m.mu.Unlock()
		if b != nil {
			if b.station != nil {
				return playbackInfo{Source: "radio", Status: "paused", Channel: b.station.Name}
			}
			return browserInfo(b.state, true)
		}
		s := sound.CurrentPlayback(ctx)
		p := playbackInfo{Source: "native", Status: "unknown"}
		if !s.Present {
			return p
		}
		if s.PlayerState != "" {
			p.Status = strings.ToLower(s.PlayerState)
		}
		if p.Status == "playing" || p.Status == "paused" {
			p.Title = mediaLabel(s.Title)
			p.Subtitle = mediaLabel(s.Subtitle)
			if s.OffsetKnown {
				p.Position = new(float64(s.OffsetMS) / 1000)
			}
			if s.DurationMS > 0 {
				p.Duration = float64(s.DurationMS) / 1000
			}
		}
		return p
	}
	active := t.active
	if t.station != nil {
		p := playbackInfo{Source: "radio", Status: "connecting", Channel: t.station.Name, Title: t.track}
		if active {
			p.Status = "playing"
		}
		m.mu.Unlock()
		return p
	}
	m.mu.Unlock()
	if !active {
		return playbackInfo{Source: browserSource(t.vk), Status: "connecting"}
	}
	state := playerlink.Current(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current != t {
		return playbackInfo{Source: "unknown", Status: "changed"}
	}
	return browserInfo(state, false)
}

func (p playbackInfo) spoken() string {
	prefix := "Сейчас играет "
	if p.Status == "paused" {
		prefix = "На паузе "
	}
	if p.Source == "radio" {
		if p.Title != "" {
			return "На " + p.Channel + " сейчас играет " + p.Title + "."
		}
		if p.Status == "paused" {
			return prefix + p.Channel + "."
		}
		return "Это " + p.Channel + ". Название трека пока не пришло."
	}
	if p.Source == "vk_music" {
		if p.Title == "" {
			return "Это VK Музыка. Название пока недоступно."
		}
		return prefix + "«" + p.Title + "» в ВК Музыке."
	}
	if p.Source != "youtube" {
		return "Плеер сменился. Спроси ещё раз."
	}
	if p.Title == "" {
		return "Это YouTube. Название ролика пока недоступно."
	}
	answer := "На Ютубе сейчас «" + p.Title + "»."
	if p.Status == "paused" {
		answer = "На паузе ролик «" + p.Title + "» с Ютуба."
	}
	if p.Chapter != "" && p.Chapter != p.Title {
		answer += " Глава «" + p.Chapter + "»."
	}
	return answer
}

var nowQuestion = regexp.MustCompile(`^(?:(?:подскажи|скажи|определи|назови) (?:мне )?)?(?:(?:какая песня|какая музыка|какой трек|какой клип|какое видео|какой ролик|какая композиция|что за (?:трек|песня|музыка|композиция|песенка|клип|видео|ролик|баттл|радио|радиостанция))(?: (?:сейчас|тут|у нас|у меня|это|играет|звучит|идет|включено|на ютубе|на паузе|было|играло)){0,4}|что (?:у нас |у меня |там |тут )?(?:сейчас )?(?:играет|звучит|включено|на паузе)(?: сейчас| на ютубе)?|кто (?:сейчас )?(?:это )?(?:поет|исполняет|играет)|(?:как называется|название) (?:этот |эта |текущий |текущая |этого |этой )?(?:песня|трек|песни|трека|клип|ролик|музыка|видео|композиция|баттл))$`)

func transportAction(raw string) string {
	text := strings.ReplaceAll(mediaText(raw), "ё", "е")
	text = strings.TrimPrefix(text, "алиса ")
	text = strings.TrimPrefix(text, "пожалуйста ")
	text = strings.TrimSuffix(text, " пожалуйста")
	if action := playback.Command(text); action != "" {
		return action
	}
	switch text {
	case "на паузу", "паузу", "поставь паузу", "поставь на паузу музыку", "поставь видео на паузу", "поставь ютуб на паузу", "пауза на ютубе", "приостановить", "поставь на паузу ютуб", "поставь на паузу видео":
		return "pause"
	case "продолжить", "продолжи играть", "продолжи видео", "продолжи ютуб", "продолжи радио", "возобнови радио", "продолжи на ютубе", "дальше играй", "играй", "снять с паузы", "сними паузу", "воспроизведи дальше", "продолжи воспроизведение на ютубе", "продолжай воспроизведение":
		return "resume"
	case "закрой ютуб", "закрой youtube", "закрой ютьюб", "закрой ютюб", "закрой видео", "закрой ролик", "выключи youtube", "выключи ютуб", "останови ютуб":
		return "close_youtube"
	case "останови радио", "останови видео", "выключи видео", "выключи воспроизведение":
		return "stop"
	case "поставь лайк", "поставь дизлайк":
		return "rating"
	}
	if nowQuestion.MatchString(text) {
		return "info"
	}
	return ""
}

// Handle only controls for an existing stream. No search, new source,
// MCP access or Live startup is available through a firmware shortcut.
func MediaCommand(ctx context.Context, raw string) (string, bool) {
	if !sound.HasPlayer(ctx) || sound.Simulated(ctx) {
		return "", false
	}
	// The ringing alarm owns the native stop shortcut even over music.
	if alarm := sound.CurrentPlayback(ctx).Device.AlarmRinging; alarm != nil && *alarm {
		return "", false
	}
	action := transportAction(raw)
	if action == "" {
		if mediaSeekText(raw) != "" {
			localStreams.mu.Lock()
			parked := localStreams.paused != nil && localStreams.current == nil
			localStreams.mu.Unlock()
			if parked {
				return "Сначала скажи «продолжи».", true
			}
		}
		return SeekMedia(ctx, raw)
	}
	return localStreams.control(ctx, action, playerlink.Bookmark)
}

// A firmware pause may complete locally and cancel its TextInput before
// the desktop has replied. Commit only the bookmark of that same ticket.
// Do not let a subsequent resume observe the half-finished transition.
func (m *mediaStreams) park(ctx context.Context, t *streamTicket, b *bookmark, read func(context.Context) playerlink.State, recoverPause bool) (*bookmark, string) {
	saved := &bookmark{station: t.station}
	shortcut := sound.Shortcut(ctx)
	if t.station == nil {
		queryCtx := ctx
		if shortcut {
			queryCtx = context.WithoutCancel(ctx)
		}
		queryCtx, cancel := context.WithTimeout(queryCtx, 1800*time.Millisecond)
		defer cancel()
		saved.state = read(queryCtx)
		if !saved.state.CanResume() {
			return nil, "Не удалось получить позицию плеера. Попробуй ещё раз."
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if t != m.current || b != m.paused {
		return nil, "Источник уже изменился."
	}
	if !recoverPause {
		err := sound.Play(ctx, sound.Request{Command: "stop"})
		if err != nil && !(shortcut && ctx.Err() != nil) {
			return nil, "Не удалось остановить воспроизведение."
		}
	}
	// Browser decoding runs ahead of the loudspeaker. Account for the
	// initial 32 KiB of MP3 and the observed device buffer, bounded so
	// inconsistent firmware offsets cannot cause a large jump.
	native := sound.CurrentPlayback(ctx)
	if t.station == nil && !t.started.IsZero() && native.OffsetKnown && native.OffsetMS > 0 {
		ahead := time.Since(t.started).Seconds() + 32768.0/24000 - float64(native.OffsetMS)/1000
		saved.state.Position = max(0, saved.state.Position-min(6, max(0, ahead)))
	}
	m.generation++
	m.paused = saved
	m.closeLocked()
	slog.Info("orion_bookmark", "firmware", shortcut, "recovered", recoverPause)
	return saved, ""
}

func (m *mediaStreams) control(ctx context.Context, action string, read func(context.Context) playerlink.State) (string, bool) {
	youtubeOnly := action == "close_youtube"
	if youtubeOnly {
		action = "stop"
	}
	if ctx.Err() != nil && !(sound.Shortcut(ctx) && (action == "pause" || action == "stop")) {
		return "Запрос отменён.", true
	}
	if action == "pause" || action == "resume" || action == "stop" {
		m.pauseMu.Lock()
		defer m.pauseMu.Unlock()
	}
	m.mu.Lock()
	t, b := m.current, m.paused
	if t == nil && b == nil {
		m.mu.Unlock()
		if youtubeOnly {
			return "Ютуб уже закрыт.", true
		}
		return "", false
	}
	isRadio := (t != nil && t.station != nil) || (t == nil && b.station != nil)
	m.mu.Unlock()
	isVK := (t != nil && t.vk) || (t == nil && b.state.VK != "")
	if youtubeOnly && (isRadio || isVK) {
		return "Ютуб уже закрыт.", true
	}
	slog.Info("orion_control", "action", action, "radio", isRadio, "paused", t == nil)
	switch action {
	case "info":
		return m.snapshot(ctx).spoken(), true
	case "pause":
		if t == nil {
			return "Уже на паузе.", true
		}
		if _, failure := m.park(ctx, t, b, read, false); failure != "" {
			return failure, true
		}
		return "Пауза.", true
	case "stop":
		m.mu.Lock()
		if t != m.current || b != m.paused {
			m.mu.Unlock()
			return "Источник уже изменился.", true
		}
		if t != nil {
			err := sound.Play(ctx, sound.Request{Command: "stop"})
			if err != nil && !(sound.Shortcut(ctx) && ctx.Err() != nil) {
				m.mu.Unlock()
				return "Не удалось остановить воспроизведение.", true
			}
		}
		m.generation++
		m.paused = nil
		m.closeLocked()
		m.mu.Unlock()
		if err := m.release(b); err != nil {
			return "Воспроизведение остановлено. ПК не подтвердил закрытие вкладки.", true
		}
		return "Остановила.", true
	case "resume":
		if t != nil {
			if !strings.EqualFold(sound.CurrentPlayback(ctx).PlayerState, "paused") {
				return "Уже играет.", true
			}
			var failure string
			b, failure = m.park(ctx, t, b, read, true)
			if failure != "" {
				return failure, true
			}
		}
		if err := m.open(ctx, b.station, "", b, b.state.VK != ""); err != nil {
			return "Не смогла продолжить. Позиция сохранена, попробуй ещё раз.", true
		}
		return "Продолжаю.", true
	case "rating":
		return "Для этого источника оценки недоступны.", true
	case "next", "previous", "restart":
		if isVK && action != "restart" {
			return "Сейчас открыт один трек ВК. Назови следующую песню.", true
		}
		if isRadio {
			return "Это прямой эфир. Перемотка недоступна.", true
		}
		if t == nil {
			return "Сначала скажи «продолжи».", true
		}
		return doSeek(ctx, map[string]string{"next": "следующая глава", "previous": "предыдущая глава", "restart": "начни сначала"}[action])
	}
	return "", false
}

var regexpCloseVeto = regexp.MustCompile(`(?:^| )(?:не (?:закрывай|закрыть|выключай|останавливай|трогай)|зачем|когда|почему|объясни|расскажи|пауза|паузу|продолжи|продолжай|возобнови)(?: |$)`)
var conversationalRequest = regexp.MustCompile(`^(?:алиса )?(?:пожалуйста )?(?:можешь |можно |давай |будь добра |я хочу |не могла бы ты )?(?:ты )?(.+?) ?(?:пожалуйста)?$`)

// The model may select a matching action, never supply new command text.
func requestedControl(text, action string) bool {
	if action == "close_youtube" {
		verb := transportAction(text)
		return text != "" && !regexpCloseVeto.MatchString(text) && (verb == "" || verb == "stop" || verb == "close_youtube")
	}
	switch action {
	case "pause", "resume", "stop", "next", "previous", "restart":
	default:
		return false
	}
	parts := conversationalRequest.FindStringSubmatch(text)
	if parts == nil {
		return false
	}
	command := parts[1]
	for from, to := range map[string]string{"поставить ": "поставь ", "продолжить ": "продолжи ", "остановить ": "останови ", "возобновить ": "возобнови ", "снять ": "сними "} {
		if rest, ok := strings.CutPrefix(command, from); ok {
			command = to + rest
			break
		}
	}
	return transportAction(command) == action
}
