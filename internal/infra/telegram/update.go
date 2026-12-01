package telegram

import (
	"context"
	"errors"
	"log/slog"

	"github.com/sergey126992/courier-notifier/internal/app/channels"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// UpdateResult — итог обработки одного апдейта.
type UpdateResult string

// Допустимые итоги обработки апдейта.
const (
	// UpdateLinked — привязка подтверждена.
	UpdateLinked UpdateResult = "linked"
	// UpdatePrompted — отправлена подсказка, привязки нет.
	UpdatePrompted UpdateResult = "prompted"
	// UpdateRejected — токен недействителен или истёк.
	UpdateRejected UpdateResult = "rejected"
	// UpdateIgnored — апдейт не про привязку.
	UpdateIgnored UpdateResult = "ignored"
)

// UpdateOptions — зависимости обработчика апдейтов.
type UpdateOptions struct {
	// Links — сценарий привязки.
	Links *channels.LinkService
	// Bot — клиент Bot API для ответов в чат.
	Bot ports.TelegramBot
	// Logger — журнал без персональных данных.
	Logger *slog.Logger
}

// UpdateHandler — единственный обработчик `/start <token>`.
//
// Long polling и вебхук вызывают его, поэтому поведение привязки не зависит
// от способа доставки апдейта. `chat_id` передаётся только в клиент Bot API
// и в сценарий привязки, в журнал попадают лишь канал и статус.
type UpdateHandler struct {
	links  *channels.LinkService
	bot    ports.TelegramBot
	logger *slog.Logger
}

// NewUpdateHandler создаёт обработчик апдейтов.
func NewUpdateHandler(options UpdateOptions) *UpdateHandler {
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &UpdateHandler{links: options.Links, bot: options.Bot, logger: logger}
}

// Handle обрабатывает один апдейт.
func (h *UpdateHandler) Handle(ctx context.Context, update ports.BotUpdate) (UpdateResult, error) {
	chatID := update.ChatID
	if chatID == "" || update.Text == "" {
		return UpdateIgnored, nil
	}

	token, isStart := domain.ParseStartCommand(update.Text)
	if !isStart {
		return UpdateIgnored, nil
	}

	if token == "" {
		h.reply(ctx, chatID, domain.TelegramLinkHint)

		return UpdatePrompted, nil
	}

	_, err := h.links.Confirm(ctx, token, chatID)
	switch {
	case err == nil:
		h.logger.InfoContext(ctx, "Чат Telegram привязан к получателю.",
			slog.String(observability.FieldChannel, domain.ChannelTelegram.String()),
			slog.String(observability.FieldStatus, "verified"))

		return UpdateLinked, nil

	case errors.Is(err, domain.ErrTelegramLinkExpired):
		h.reply(ctx, chatID, domain.TelegramLinkExpired)

		return UpdateRejected, nil

	case errors.Is(err, domain.ErrTelegramLinkInvalid), errors.Is(err, domain.ErrTelegramChannelDisabled):
		h.reply(ctx, chatID, domain.TelegramLinkHint)

		return UpdateRejected, nil

	default:
		return UpdateRejected, err
	}
}

// reply отправляет текст бота; ошибка доставки не отменяет итог обработки.
func (h *UpdateHandler) reply(ctx context.Context, chatID, text string) {
	if err := h.bot.SendMessage(ctx, chatID, text); err != nil {
		h.logger.WarnContext(ctx, "Ответ бота не доставлен.",
			slog.String(observability.FieldChannel, domain.ChannelTelegram.String()),
			slog.String(observability.FieldStatus, "error"))
	}
}
