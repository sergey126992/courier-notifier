package domain

import (
	"regexp"
	"strings"
)

// DefaultAttemptMessageLimit — предел длины безопасного текста причины.
const DefaultAttemptMessageLimit = 200

var (
	spacePattern = regexp.MustCompile(`\s+`)
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	phonePattern = regexp.MustCompile(`\+?\d[\d\s().\-]{7,}\d`)
	tokenPattern = regexp.MustCompile(`(?i)\b(?:bearer\s+[A-Za-z0-9._~+/=\-]{8,}|(?:token|api[_-]?key|secret|password)\s*[:=]\s*[A-Za-z0-9._~+/=\-]{4,})`)
)

// SanitizeMessage очищает текст причины от персональных данных и секретов.
func SanitizeMessage(message string) string {
	return SanitizeMessageWithLimit(message, DefaultAttemptMessageLimit)
}

// SanitizeMessageWithLimit очищает текст и ограничивает его длину.
func SanitizeMessageWithLimit(message string, limit int) string {
	if limit < 32 {
		limit = 32
	}

	text := strings.TrimSpace(message)
	if text == "" {
		return ""
	}

	text = spacePattern.ReplaceAllString(text, " ")
	text = emailPattern.ReplaceAllString(text, "[email]")
	text = tokenPattern.ReplaceAllString(text, "[токен]")
	text = replacePhones(text)

	runes := []rune(text)
	if len(runes) > limit {
		text = string(runes[:limit])
	}
	return text
}

func replacePhones(text string) string {
	return phonePattern.ReplaceAllStringFunc(text, func(fragment string) string {
		digits := 0
		for _, symbol := range fragment {
			if symbol >= '0' && symbol <= '9' {
				digits++
			}
		}
		if digits >= 10 {
			return "[телефон]"
		}
		return fragment
	})
}
