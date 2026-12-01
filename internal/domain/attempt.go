package domain

import (
	"fmt"
	"strings"
	"time"
)

// Attempt — одна попытка отправки уведомления.
//
// Попытка не переписывается: история попыток только дополняется.
type Attempt struct {
	Number       int
	Class        AttemptClass
	Code         ErrorCode
	Message      string
	ProviderCode string
	At           time.Time
}

// NewAttempt проверяет и создаёт попытку с безопасным текстом причины.
func NewAttempt(number int, class AttemptClass, code ErrorCode, message, providerCode string, at time.Time) (Attempt, error) {
	if number <= 0 {
		return Attempt{}, fmt.Errorf("%w: номер попытки %d", ErrInvalidValue, number)
	}
	if !class.Valid() {
		return Attempt{}, fmt.Errorf("%w: класс попытки %q", ErrInvalidValue, class)
	}
	if code != "" && !code.Valid() {
		return Attempt{}, fmt.Errorf("%w: код причины %q", ErrInvalidValue, code)
	}
	if at.IsZero() {
		return Attempt{}, fmt.Errorf("%w: момент попытки", ErrInvalidValue)
	}

	return Attempt{
		Number:       number,
		Class:        class,
		Code:         code,
		Message:      SanitizeMessage(message),
		ProviderCode: strings.TrimSpace(providerCode),
		At:           at,
	}, nil
}
