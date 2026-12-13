package main

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Local opt-in for short, explicit Station requests only. A passing phrase
// still goes through the regular GPT tool selection and media guards.
var directMusic = regexp.MustCompile(`^(?:включи|вруби|поставь|запусти) (?:.+ )?(?:музык[ауи]|песн[юия]|трек[иа]?|радио|радиостанцию|ют[ую]б[ае]?|ютьюб[ае]?|вк|европу плюс|плейлист|альбом|баттл|кубок мц|волну)(?: |$)`)
var liveSource = regexp.MustCompile(`(?:^| )(?:радио|радиостанцию|ют[ую]б[ае]?|ютьюб[ае]?|вк|баттл|кубок мц|европу плюс)(?: |$)`)
var exclude = regexp.MustCompile(`(?:^| )(?:не|никогда|отмени|удали|отключи|сбрось|выключи|позвони|сообщение|отправь|напиши|купи|закажи|затем|потом|фразу|скажи|повтори|цитата|алиса|навык|будто|если|вдруг)(?: |$)| и (?:включи|запусти|поставь|сделай|разбуди) `)

func stationCommand(s string) string {
	if !utf8.ValidString(s) || len(s) > 360 || strings.ContainsAny(s, "\r\n/;:") || exclude.MatchString(s) {
		return ""
	}
	s = strings.TrimSpace(strings.TrimPrefix(s, "станция "))
	s = strings.TrimPrefix(s, "пожалуйста ")
	s = strings.TrimSuffix(s, " пожалуйста")
	s = strings.ReplaceAll(s, "кубок эмоции", "кубок мц")
	s = strings.ReplaceAll(s, "мой музыку", "мою музыку")
	if strings.HasSuffix(s, "музыку в века") {
		s = strings.TrimSuffix(s, "в века") + "в вк"
	}
	if directMusic.MatchString(s) && liveSource.MatchString(s) && !strings.Contains(s, "будильник") {
		return s
	}
	return ""
}
