package telegram

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// separatorTextLink — разделитель текста и строки трекинга.
const separatorTextLink = "\n\n"

// ChannelOptions — зависимости канала Telegram.
type ChannelOptions struct {
	// Bot — клиент Bot API.
	Bot ports.TelegramBot
	// Bindings — привязки каналов.
	Bindings ports.ChannelBindingRepository
	// Queries — база для чтения привязки и её отзыва.
	Queries ports.Querier
	// Clock — источник текущего времени.
	Clock ports.Clock
	// Logger — журнал без персональных данных.
	Logger *slog.Logger
	// MessageLimit — предел длины сообщения.
	MessageLimit int
	// DefaultRetryAfter — пауза лимита, если Telegram её не прислал.
	DefaultRetryAfter time.Duration
}

// Sender — канал Telegram поверх Bot API.
//
// Адрес доставки — `chat_id` активной подтверждённой привязки. Нет привязки —
// канал недоступен заранее: это бизнес-причина без повтора, по которой
// работает замещение следующим каналом.
type Sender struct {
	bot               ports.TelegramBot
	bindings          ports.ChannelBindingRepository
	queries           ports.Querier
	clock             ports.Clock
	logger            *slog.Logger
	messageLimit      int
	defaultRetryAfter time.Duration
}

var _ ports.ChannelSender = (*Sender)(nil)

// NewSender создаёт канал Telegram.
func NewSender(options ChannelOptions) *Sender {
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	limit := options.MessageLimit
	if limit <= 0 {
		limit = domain.DefaultTelegramMessageLimit
	}

	return &Sender{
		bot:               options.Bot,
		bindings:          options.Bindings,
		queries:           options.Queries,
		clock:             options.Clock,
		logger:            logger,
		messageLimit:      limit,
		defaultRetryAfter: options.DefaultRetryAfter,
	}
}

// Send доставляет сообщение в чат активной привязки.
//
// Недоступный или заблокированный чат отзывает привязку: следующие
// уведомления идут следующим каналом, а не повторяют отказ.
func (s *Sender) Send(ctx context.Context, message ports.ChannelMessage, text ports.TextProvider) error {
	binding, err := s.bindings.FindActive(ctx, s.queries, message.RecipientID.Int64(), domain.ChannelTelegram)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return domain.ErrChannelUnavailable
		}
		return domain.ErrSendFailed
	}
	if binding.VerifiedAt == nil {
		return domain.ErrChannelUnavailable
	}

	content, err := text(domain.DefaultLocale())
	if err != nil {
		return err
	}

	body := ComposeText(content.Body, s.messageLimit)
	if body == "" {
		return domain.ErrTemplateNotFound
	}

	if err := s.bot.SendMessage(ctx, binding.Address, body); err != nil {
		mapped := MapError(err, s.clock.Now(), s.defaultRetryAfter)

		if errors.Is(mapped, domain.ErrTelegramChatNotFound) {
			s.revoke(ctx, binding, message)
		}

		s.logFailure(ctx, message, mapped)

		return mapped
	}

	return nil
}

// revoke отзывает привязку недоступного чата.
func (s *Sender) revoke(ctx context.Context, binding ports.ChannelBindingRecord, message ports.ChannelMessage) {
	if err := s.bindings.Revoke(ctx, s.queries, binding.ID, s.clock.Now()); err != nil {
		s.logger.WarnContext(ctx, "Привязка недоступного чата не отозвана.",
			slog.Int64(observability.FieldNotificationID, message.NotificationID.Int64()),
			slog.String(observability.FieldChannel, domain.ChannelTelegram.String()),
			slog.String(observability.FieldErrorCode, domain.ErrorCodeSendFailed.String()))
	}
}

// logFailure пишет причину отказа без `chat_id` и текста сообщения.
func (s *Sender) logFailure(ctx context.Context, message ports.ChannelMessage, err error) {
	_, code, _ := domain.Classify(err)

	s.logger.WarnContext(ctx, "Отправка сообщения Telegram завершилась ошибкой.",
		slog.Int64(observability.FieldNotificationID, message.NotificationID.Int64()),
		slog.Int64(observability.FieldRecipientID, message.RecipientID.Int64()),
		slog.String(observability.FieldChannel, domain.ChannelTelegram.String()),
		slog.String(observability.FieldErrorCode, code.String()))
}

// ComposeText собирает текст в пределах лимита с сохранением строки трекинга.
//
// Сокращается только основной текст: последняя строка (ссылка трекинга)
// остаётся целой, даже если она одна длиннее лимита.
func ComposeText(body string, limit int) string {
	if limit <= 0 {
		limit = domain.DefaultTelegramMessageLimit
	}

	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return ""
	}

	lines := strings.Split(trimmed, "\n")
	link := strings.TrimSpace(lines[len(lines)-1])
	head := strings.TrimSpace(strings.Join(lines[:len(lines)-1], "\n"))

	if head == "" {
		// Ссылка одна: она остаётся целой даже длиннее лимита.
		return link
	}

	text := head + separatorTextLink + link
	if len([]rune(text)) <= limit {
		return text
	}

	available := limit - len([]rune(link)) - len([]rune(separatorTextLink))
	if available < 1 {
		return link
	}

	shortened := strings.TrimSpace(truncateRunes(head, available))
	if shortened == "" {
		return link
	}

	return shortened + separatorTextLink + link
}

// truncateRunes сокращает строку по границе символов.
func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	if limit <= 0 {
		return ""
	}

	return strings.TrimSpace(string(runes[:limit]))
}
