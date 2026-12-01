package fcm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Значения по умолчанию и границы ответа FCM.
const (
	// DefaultEndpoint — адрес FCM HTTP v1.
	DefaultEndpoint = "https://fcm.googleapis.com"
	// endpointTemplate — путь метода отправки сообщения.
	endpointTemplate = "/v1/projects/%s/messages:send"
	// maxResponseBytes ограничивает тело ответа.
	maxResponseBytes = 1 << 20
	// unregisteredCode — признак отозванного токена в теле ошибки.
	unregisteredCode = "UNREGISTERED"
	// defaultRateLimit — пауза лимита, если FCM её не прислал.
	defaultRateLimit = 30 * time.Second
)

// ProviderOptions — настройки реального провайдера FCM.
type ProviderOptions struct {
	// ProjectID — идентификатор проекта Firebase.
	ProjectID string
	// Endpoint — базовый адрес FCM; пусто — адрес по умолчанию.
	Endpoint string
	// HTTP — HTTP-клиент; nil — клиент с таймаутом 10 секунд.
	HTTP *http.Client
	// Tokens — источник токена доступа.
	Tokens TokenSource
	// Retries — число внутренних повторов идемпотентных ответов.
	Retries int
	// RetrySleep — пауза внутреннего повтора.
	RetrySleep time.Duration
	// Clock — источник текущего времени.
	Clock ports.Clock
	// Logger — журнал без персональных данных.
	Logger *slog.Logger
}

// Provider — провайдер push FCM HTTP v1.
type Provider struct {
	projectID  string
	endpoint   string
	client     *http.Client
	tokens     TokenSource
	retries    int
	retrySleep time.Duration
	clock      ports.Clock
	logger     *slog.Logger
}

var _ ports.PushProvider = (*Provider)(nil)

// NewProvider создаёт провайдер FCM.
func NewProvider(options ProviderOptions) *Provider {
	client := options.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	endpoint := strings.TrimRight(options.Endpoint, "/")
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}

	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &Provider{
		projectID:  options.ProjectID,
		endpoint:   endpoint,
		client:     client,
		tokens:     options.Tokens,
		retries:    max(0, options.Retries),
		retrySleep: options.RetrySleep,
		clock:      options.Clock,
		logger:     logger,
	}
}

// Send доставляет сообщение на один токен устройства.
//
// Повторяются только идемпотентные ответы: `429`, `5xx`, таймаут. Ответ
// «токен не зарегистрирован» отзывает токен и даёт бизнес-причину, по которой
// канал заменяется следующим.
func (p *Provider) Send(ctx context.Context, message ports.PushProviderMessage) error {
	payload, err := json.Marshal(fcmPayload(message))
	if err != nil {
		return domain.ErrPushProviderRejected
	}

	url := p.endpoint + strings.Replace(endpointTemplate, "%s", p.projectID, 1)

	attempts := p.retries + 1
	var last error

	for attempt := 0; attempt < attempts; attempt++ {
		attemptErr := p.deliver(ctx, url, payload)
		if attemptErr == nil {
			return nil
		}
		last = attemptErr

		if !retryable(attemptErr) || attempt == attempts-1 {
			return attemptErr
		}

		p.sleep(ctx)
	}

	return last
}

// deliver выполняет один запрос к FCM.
func (p *Provider) deliver(ctx context.Context, url string, payload []byte) error {
	accessToken, err := p.tokens.AccessToken(ctx)
	if err != nil {
		return domain.ErrPushProviderUnavailable
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return domain.ErrPushProviderUnavailable
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+accessToken)

	response, err := p.client.Do(request)
	if err != nil {
		return domain.ErrPushProviderUnavailable
	}
	defer func() { _ = response.Body.Close() }()

	body, readErr := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if readErr != nil {
		return domain.ErrPushProviderUnavailable
	}

	return p.mapResponse(response.StatusCode, response.Header, body)
}

// mapResponse переводит ответ FCM в типизированную причину домена.
func (p *Provider) mapResponse(status int, header http.Header, body []byte) error {
	switch {
	case status >= 200 && status < 300:
		return nil

	case status == http.StatusNotFound || status == http.StatusGone:
		if isUnregistered(body) {
			return domain.ErrDeviceUnregistered
		}
		return domain.ErrPushProviderRejected

	case status == http.StatusTooManyRequests:
		retryAfter := retryAfterOf(header, body)
		if retryAfter <= 0 {
			retryAfter = defaultRateLimit
		}
		return domain.WithRetryAfter(domain.ErrPushProviderRateLimited, p.clock.Now().Add(retryAfter))

	case status >= 500:
		return domain.ErrPushProviderUnavailable

	default:
		if status >= 400 {
			return domain.ErrPushProviderRejected
		}
		return domain.ErrPushProviderUnavailable
	}
}

// retryable сообщает, что причину имеет смысл повторить.
func retryable(err error) bool {
	return err == nil ||
		errors.Is(err, domain.ErrPushProviderUnavailable) ||
		errors.Is(err, domain.ErrPushProviderRateLimited)
}

// sleep выдерживает паузу внутреннего повтора с учётом отмены контекста.
func (p *Provider) sleep(ctx context.Context) {
	if p.retrySleep <= 0 {
		return
	}

	timer := time.NewTimer(p.retrySleep)
	defer timer.Stop()

	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// fcmPayload собирает тело запроса FCM без персональных данных.
func fcmPayload(message ports.PushProviderMessage) map[string]any {
	return map[string]any{
		"message": map[string]any{
			"token":        message.Token,
			"notification": map[string]any{"body": message.Body},
			"data": map[string]any{
				"notification_id": strconv.FormatInt(message.NotificationID.Int64(), 10),
				"template":        message.Template.String(),
			},
		},
	}
}

// isUnregistered сообщает, что FCM отозвал токен.
func isUnregistered(body []byte) bool {
	var payload struct {
		Error struct {
			Details []struct {
				ErrorCode string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return false
	}

	for _, detail := range payload.Error.Details {
		if detail.ErrorCode == unregisteredCode {
			return true
		}
	}

	return false
}

// retryAfterOf читает паузу лимита из заголовка или тела ответа.
func retryAfterOf(header http.Header, body []byte) time.Duration {
	if value := header.Get("Retry-After"); value != "" {
		if seconds, err := time.ParseDuration(value + "s"); err == nil && seconds > 0 {
			return seconds
		}
	}

	var payload struct {
		Error struct {
			Details []struct {
				RetryDelay string `json:"retryDelay"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err == nil {
		for _, detail := range payload.Error.Details {
			if seconds, err := time.ParseDuration(strings.TrimSuffix(detail.RetryDelay, "s") + "s"); err == nil && seconds > 0 {
				return seconds
			}
		}
	}

	return 0
}
