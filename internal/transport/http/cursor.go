package http

import (
	"encoding/base64"
	"strconv"
	"strings"
)

// cursorPrefix — префикс содержимого курсора.
const cursorPrefix = "id:"

// encodeCursor собирает непрозрачный курсор страницы по идентификатору.
func encodeCursor(id int64) string {
	value := cursorPrefix + strconv.FormatInt(id, 10)
	return base64.RawURLEncoding.EncodeToString([]byte(value))
}

// decodeCursor разбирает курсор страницы.
//
// Пустой курсор — первая страница. Повреждённый или подделанный курсор
// даёт false: вызывающий отвечает понятным отказом, а не пустым списком.
func decodeCursor(raw string) (int64, bool, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return 0, false, true
	}

	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return 0, false, false
	}

	text := string(decoded)
	if !strings.HasPrefix(text, cursorPrefix) {
		return 0, false, false
	}

	id, err := strconv.ParseInt(strings.TrimPrefix(text, cursorPrefix), 10, 64)
	if err != nil || id < 0 {
		return 0, false, false
	}

	return id, true, true
}
