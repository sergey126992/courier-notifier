// Package telegram реализует канал Telegram и приём апдейтов бота поверх
// Bot API: HTTP-клиент, фейковый клиент для тестов, канал отправки, обработчик
// `/start <token>`, long polling и обработчик вебхука.
//
// Токен бота, `chat_id` и тексты сообщений в журнал и тексты ошибок не
// попадают: сообщения постоянные, а статус ответа отдаётся отдельно.
package telegram

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// APIError — отказ Bot API: статус ответа, описание и пауза из ответа.
//
// Описание используется только для распознавания причины и никогда не
// попадает в коды и сообщения об ошибках.
type APIError struct {
	// Status — код ответа HTTP; 0 — ответа не было.
	Status int
	// Description — описание от Telegram.
	Description string
	// RetryAfter — пауза из ответа для лимита частоты.
	RetryAfter time.Duration
}

// Error возвращает постоянный текст без описания провайдера.
func (e *APIError) Error() string { return "отказ Bot API Telegram" }

// apiResponse — тело ответа Bot API.
type apiResponse struct {
	OK          bool            `json:"ok"`
	Description string          `json:"description"`
	Result      json.RawMessage `json:"result"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

// parseResponse разбирает ответ Bot API и возвращает результат или отказ.
func parseResponse(status int, body []byte, header http.Header) (json.RawMessage, error) {
	var payload apiResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &APIError{Status: status, Description: "нечитаемый ответ"}
	}

	if status < 200 || status >= 300 || !payload.OK {
		retryAfter := time.Duration(payload.Parameters.RetryAfter) * time.Second
		if retryAfter <= 0 {
			retryAfter = parseRetryAfterHeader(header)
		}

		return nil, &APIError{Status: status, Description: payload.Description, RetryAfter: retryAfter}
	}

	return payload.Result, nil
}

// parseRetryAfterHeader читает паузу из заголовка Retry-After.
func parseRetryAfterHeader(header http.Header) time.Duration {
	if header == nil {
		return 0
	}

	value := header.Get("Retry-After")
	if value == "" {
		return 0
	}

	seconds, err := time.ParseDuration(value + "s")
	if err != nil || seconds <= 0 {
		return 0
	}

	return seconds
}

// invalidResponse — ответ 2xx с нечитаемым телом.
func invalidResponse(status int) error {
	return &APIError{Status: status, Description: fmt.Sprintf("ответ %d", status)}
}
