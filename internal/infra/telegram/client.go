package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sergey126992/courier-notifier/internal/ports"
)

// maxResponseBytes ограничивает тело ответа Bot API.
const maxResponseBytes = 1 << 20

// HTTPOptions — настройки HTTP-клиента Bot API.
type HTTPOptions struct {
	// Token — токен бота: входит только в адрес запроса.
	Token string
	// APIURL — базовый адрес Bot API.
	APIURL string
	// Timeout ограничивает один запрос.
	Timeout time.Duration
	// Retries — число повторов транспорта для идемпотентных ошибок.
	Retries int
	// Client — HTTP-клиент; nil — клиент с таймаутом из Timeout.
	Client *http.Client
}

// HTTPBot — клиент Bot API поверх net/http.
type HTTPBot struct {
	token   string
	apiURL  string
	timeout time.Duration
	retries int
	client  *http.Client
}

var _ ports.TelegramBot = (*HTTPBot)(nil)

// NewHTTPBot создаёт клиент Bot API.
func NewHTTPBot(options HTTPOptions) *HTTPBot {
	client := options.Client
	if client == nil {
		timeout := options.Timeout
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
		client = &http.Client{Timeout: timeout}
	}

	return &HTTPBot{
		token:   strings.TrimSpace(options.Token),
		apiURL:  strings.TrimRight(strings.TrimSpace(options.APIURL), "/"),
		timeout: options.Timeout,
		retries: max(0, options.Retries),
		client:  client,
	}
}

// GetUpdates читает апдейты бота методом getUpdates.
func (b *HTTPBot) GetUpdates(ctx context.Context, offset *int64, limit, timeoutSeconds int) ([]ports.BotUpdate, error) {
	form := url.Values{}
	form.Set("limit", strconv.Itoa(max(1, limit)))
	form.Set("timeout", strconv.Itoa(max(0, timeoutSeconds)))
	if offset != nil {
		form.Set("offset", strconv.FormatInt(*offset, 10))
	}

	result, err := b.call(ctx, "getUpdates", form, b.timeout+time.Duration(max(0, timeoutSeconds))*time.Second)
	if err != nil {
		return nil, err
	}

	var updates []updatePayload
	if err := json.Unmarshal(result, &updates); err != nil {
		return nil, invalidResponse(http.StatusOK)
	}

	parsed := make([]ports.BotUpdate, 0, len(updates))
	for _, update := range updates {
		parsed = append(parsed, update.toBotUpdate())
	}

	return parsed, nil
}

// SendMessage отправляет текстовое сообщение в чат.
func (b *HTTPBot) SendMessage(ctx context.Context, chatID, text string) error {
	form := url.Values{}
	form.Set("chat_id", chatID)
	form.Set("text", text)

	_, err := b.call(ctx, "sendMessage", form, b.timeout)
	return err
}

// GetMe возвращает сведения о боте для самопроверки.
func (b *HTTPBot) GetMe(ctx context.Context) (ports.BotInfo, error) {
	result, err := b.call(ctx, "getMe", url.Values{}, b.timeout)
	if err != nil {
		return ports.BotInfo{}, err
	}

	var me struct {
		Username string `json:"username"`
	}
	if err := json.Unmarshal(result, &me); err != nil {
		return ports.BotInfo{}, invalidResponse(http.StatusOK)
	}

	return ports.BotInfo{Username: me.Username}, nil
}

// call выполняет метод Bot API с ограниченным числом повторов транспорта.
func (b *HTTPBot) call(ctx context.Context, method string, form url.Values, timeout time.Duration) (json.RawMessage, error) {
	if b.token == "" {
		return nil, &APIError{Status: 0, Description: "токен бота не задан"}
	}

	attempts := b.retries + 1
	endpoint := b.apiURL + "/bot" + b.token + "/" + method

	var lastErr error

	for attempt := 0; attempt < attempts; attempt++ {
		result, err := b.request(ctx, endpoint, form, timeout)
		if err == nil {
			return result, nil
		}
		lastErr = err

		var apiErr *APIError
		if errors.As(lastErr, &apiErr) && apiErr.Status != 0 && apiErr.Status < 500 {
			// Бизнес-ответ повторять бессмысленно.
			return nil, lastErr
		}
	}

	return nil, lastErr
}

// request выполняет один запрос и разбирает ответ.
func (b *HTTPBot) request(ctx context.Context, endpoint string, form url.Values, timeout time.Duration) (result json.RawMessage, err error) {
	requestCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		requestCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, endpoint, bytes.NewBufferString(form.Encode()))
	if err != nil {
		return nil, &APIError{Status: 0, Description: "запрос не собран"}
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	response, err := b.client.Do(request)
	if err != nil {
		return nil, &APIError{Status: 0, Description: "запрос не выполнен"}
	}
	defer func() { _ = response.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err != nil {
		return nil, &APIError{Status: response.StatusCode, Description: "ответ не прочитан"}
	}

	return parseResponse(response.StatusCode, body, response.Header)
}

// ParseUpdate разбирает тело апдейта Bot API.
//
// Используется вебхуком: тело приходит целиком, а не в списке getUpdates.
func ParseUpdate(body []byte) (ports.BotUpdate, error) {
	var payload updatePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return ports.BotUpdate{}, invalidResponse(0)
	}

	return payload.toBotUpdate(), nil
}

// updatePayload — апдейт Bot API, нужный для привязки.
type updatePayload struct {
	UpdateID int64 `json:"update_id"`
	Message  *struct {
		Text string `json:"text"`
		Chat *struct {
			ID json.Number `json:"id"`
		} `json:"chat"`
	} `json:"message"`
}

// toBotUpdate переводит апдейт в разобранный вид.
func (u updatePayload) toBotUpdate() ports.BotUpdate {
	update := ports.BotUpdate{UpdateID: u.UpdateID}
	if u.Message == nil {
		return update
	}

	update.Text = u.Message.Text
	if u.Message.Chat != nil {
		update.ChatID = fmt.Sprint(u.Message.Chat.ID)
	}

	return update
}
