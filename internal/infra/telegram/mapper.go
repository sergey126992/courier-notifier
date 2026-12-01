package telegram

import (
	"errors"
	"strings"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
)

// Признаки отказа в описании ответа Bot API.
const (
	// chatNotFoundMarker — чат не найден.
	chatNotFoundMarker = "chat not found"
	// botBlockedMarker — пользователь заблокировал бота.
	botBlockedMarker = "bot was blocked by the user"
)

// Коды ответов Bot API, которые разбираются отдельно.
const (
	statusBadRequest      = 400
	statusUnauthorized    = 401
	statusForbidden       = 403
	statusTooManyRequests = 429
)

// MapError переводит отказ Bot API в типизированную причину домена.
//
// Описание ответа используется только для распознавания недоступного чата;
// в код и текст ошибки оно не попадает. Вложенная ошибка транспорта не
// сохраняется: её текст может содержать адрес запроса с токеном бота.
func MapError(err error, now time.Time, defaultRetryAfter time.Duration) error {
	if err == nil {
		return nil
	}

	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		// Сеть, таймаут, нечитаемое тело: инфраструктурный сбой с повтором.
		return domain.ErrTelegramAPIFailed
	}

	description := strings.ToLower(apiErr.Description)

	switch {
	case apiErr.Status == statusTooManyRequests:
		retryAfter := apiErr.RetryAfter
		if retryAfter <= 0 {
			retryAfter = defaultRetryAfter
		}
		if retryAfter <= 0 {
			retryAfter = time.Minute
		}
		return domain.WithRetryAfter(domain.ErrTelegramRateLimited, now.Add(retryAfter))

	case apiErr.Status == statusBadRequest && strings.Contains(description, chatNotFoundMarker):
		return domain.ErrTelegramChatNotFound

	case apiErr.Status == statusForbidden && strings.Contains(description, botBlockedMarker):
		return domain.ErrTelegramChatNotFound

	case apiErr.Status == statusUnauthorized, apiErr.Status == 0, apiErr.Status >= 500:
		return domain.ErrTelegramAPIFailed

	case apiErr.Status >= 400:
		return domain.ErrTelegramRequestRejected

	default:
		return domain.ErrTelegramAPIFailed
	}
}
