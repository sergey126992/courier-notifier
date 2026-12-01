package telegram

import (
	"context"
	"crypto/subtle"
	"log/slog"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability"
)

// WebhookResult — итог приёма апдейта через вебхук.
type WebhookResult struct {
	// Status — код ответа HTTP.
	Status int
	// Code — код причины отказа; пусто при успехе.
	Code domain.ErrorCode
}

// Коды ответа вебхука.
const (
	// WebhookOK — апдейт принят.
	WebhookOK = 200
	// WebhookForbidden — секрет не совпал, апдейт отброшен.
	WebhookForbidden = 403
)

// WebhookOptions — настройки обработчика вебхука.
type WebhookOptions struct {
	// Handler — обработчик апдейтов.
	Handler *UpdateHandler
	// Secret — секрет из конфигурации; пустой секрет запрещает приём.
	Secret string
	// Logger — журнал без секретов и адресов.
	Logger *slog.Logger
}

// Webhook — приём апдейтов бота через защищённый вебхук.
type Webhook struct {
	handler *UpdateHandler
	secret  string
	logger  *slog.Logger
}

// NewWebhook создаёт обработчик вебхука.
func NewWebhook(options WebhookOptions) *Webhook {
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &Webhook{handler: options.Handler, secret: options.Secret, logger: logger}
}

// Serve проверяет секрет и обрабатывает апдейт из тела запроса.
//
// Неверный секрет даёт отказ и отброшенный апдейт; ошибка обработки не
// превращается в повтор: апдейт уже получен, а второго эффекта быть не должно.
func (w *Webhook) Serve(ctx context.Context, secretHeader string, body []byte) WebhookResult {
	if w.secret == "" || subtle.ConstantTimeCompare([]byte(w.secret), []byte(secretHeader)) != 1 {
		w.logger.WarnContext(ctx, "Апдейт Telegram отброшен: секрет вебхука не совпал.",
			slog.String(observability.FieldChannel, domain.ChannelTelegram.String()),
			slog.String(observability.FieldErrorCode, domain.ErrorCodeTelegramWebhookSecret.String()))

		return WebhookResult{Status: WebhookForbidden, Code: domain.ErrorCodeTelegramWebhookSecret}
	}

	update, err := ParseUpdate(body)
	if err != nil {
		w.logger.WarnContext(ctx, "Тело апдейта Telegram не разобрано.",
			slog.String(observability.FieldChannel, domain.ChannelTelegram.String()),
			slog.String(observability.FieldStatus, "error"))

		return WebhookResult{Status: WebhookOK}
	}

	if _, handleErr := w.handler.Handle(ctx, update); handleErr != nil {
		w.logger.WarnContext(ctx, "Обработка апдейта Telegram завершилась ошибкой.",
			slog.String(observability.FieldChannel, domain.ChannelTelegram.String()),
			slog.String(observability.FieldStatus, "error"))
	}

	return WebhookResult{Status: WebhookOK}
}
