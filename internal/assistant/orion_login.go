package assistant

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"quasarbridge/internal/dialogue"
	"quasarbridge/internal/playerlink"
	"quasarbridge/internal/sound"
)

var errProfileLogin = errors.New("нужен повторный вход в YouTube на компьютере")

// An utterance from the same station can answer one pending question.
// Only raw speech is inspected. No tool parameter can open a browser.
type loginOffer struct {
	sync.Mutex
	speaker, owner string
	deadline       time.Time
}

var pendingLogin loginOffer

func (p *loginOffer) ask(ctx context.Context, owner string, audio bool) string {
	message := "Для сводки нужен повторный вход в YouTube."
	if audio {
		message = "YouTube запросил проверку на колонке. Для плеера подключи отдельную сессию в установщике Орион."
	}
	if owner == "" || ctx.Err() != nil || !sound.HasPlayer(ctx) || sound.Simulated(ctx) || sound.Shortcut(ctx) {
		if audio {
			return message
		}
		return message + " Подключи панель YouTube на компьютере."
	}
	p.Lock()
	p.speaker = dialogue.SpeakerKey(ctx)
	p.owner = owner
	p.deadline = time.Now().Add(time.Minute)
	p.Unlock()
	return message + " Открыть страницу входа на компьютере?"
}
func (p *loginOffer) answer(ctx context.Context, owner func() string, open func(context.Context) bool) (string, bool) {
	if ctx.Err() != nil || !sound.HasPlayer(ctx) || sound.Simulated(ctx) || sound.Shortcut(ctx) {
		return "", false
	}
	raw := strings.TrimPrefix(mediaText(sound.MediaInput(ctx)), "алиса ")
	if raw == "" {
		return "", false
	}
	p.Lock()
	if p.owner == "" || p.speaker != dialogue.SpeakerKey(ctx) {
		p.Unlock()
		return "", false
	}
	id, until := p.owner, p.deadline
	p.owner = ""
	p.Unlock()
	if time.Now().After(until) {
		return "", false
	}
	switch raw {
	case "нет", "не надо", "не открывай", "нет не надо", "отмена", "нет спасибо":
		return "Хорошо, не открываю.", true
	case "да", "давай", "открой", "открывай", "да открой", "да открывай", "да давай", "открой вход", "открой страницу", "открой страницу входа", "да открой страницу входа", "да открой страницу", "открой страницу входа на компьютере", "открой на компьютере":
		if id != owner() {
			return "Подключение изменилось. Повтори запрос.", true
		}
		if open(ctx) {
			return "Открываю YouTube на компьютере. После входа закрой окно Firefox.", true
		}
		return "Не удалось открыть окно. Проверь подключение компьютера и закрой отдельный Firefox.", true
	}
	return "", false
}
func loginReply(ctx context.Context) (string, bool) {
	return pendingLogin.answer(ctx, playerlink.FeedGeneration, playerlink.OpenLogin)
}
