package wire

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	PresencePath     = "/presence"
	PresenceInterval = 15 * time.Second
)

type Fields struct {
	Nickname string `json:"nickname,omitempty"`
	System   string `json:"system,omitempty"`
}

type Report struct {
	Session string `json:"session"`
	Fields
}

func ValidText(value string, limit int) bool {
	return utf8.RuneCountInString(value) <= limit && strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	}) < 0
}

func (fields *Fields) Normalize() bool {
	fields.Nickname = strings.TrimSpace(fields.Nickname)
	fields.System = strings.TrimSpace(fields.System)
	return ValidText(fields.Nickname, 32) && ValidText(fields.System, 120)
}
