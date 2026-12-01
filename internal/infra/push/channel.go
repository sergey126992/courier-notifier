// Package push реализует канал push поверх активных токенов устройств.
//
// Провайдер выбирается конфигурацией: фейковый журнал-симулятор без сети или
// FCM HTTP v1. Обе реализации проходят один и тот же набор проверок, поэтому
// смена провайдера не меняет поведение канала и журнала уведомлений.
//
// Токен устройства — персональные данные: он не логируется и не попадает
// в тексты ошибок, в журнал идёт только отпечаток и платформа.
package push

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

// ChannelOptions — зависимости канала push.
type ChannelOptions struct {
	// Tokens — токены устройств.
	Tokens ports.DeviceTokenRepository
	// Queries — база для чтения и отзыва токенов.
	Queries ports.Querier
	// Provider — провайдер доставки.
	Provider ports.PushProvider
	// Clock — источник текущего времени.
	Clock ports.Clock
	// Logger — журнал без персональных данных.
	Logger *slog.Logger
}

// Channel — канал push по активным токенам получателя.
//
// Отсутствие действующего токена — не сбой канала: это бизнес-причина
// `NOTIFICATION_PUSH_TOKEN_MISSING`, по которой работает замещение следующим
// каналом и не создаётся запись очереди отказов.
type Channel struct {
	tokens   ports.DeviceTokenRepository
	queries  ports.Querier
	provider ports.PushProvider
	clock    ports.Clock
	logger   *slog.Logger
}

var _ ports.ChannelSender = (*Channel)(nil)

// NewChannel создаёт канал push.
func NewChannel(options ChannelOptions) *Channel {
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &Channel{
		tokens:   options.Tokens,
		queries:  options.Queries,
		provider: options.Provider,
		clock:    options.Clock,
		logger:   logger,
	}
}

// Send доставляет сообщение на действующие токены получателя.
//
// Первый успешный токен завершает отправку. Отозванный провайдером токен
// отзывается в базе и больше не используется, отправка идёт следующим.
func (c *Channel) Send(ctx context.Context, message ports.ChannelMessage, text ports.TextProvider) error {
	tokens, err := c.tokens.ListActive(ctx, c.queries, message.RecipientID)
	if err != nil {
		return domain.ErrSendFailed
	}
	if len(tokens) == 0 {
		return domain.ErrPushTokenMissing
	}

	content, err := text(domain.DefaultLocale())
	if err != nil {
		return err
	}

	body := pushBody(content)
	if body == "" {
		return domain.ErrTemplateNotFound
	}

	var lastBusiness, lastInfrastructure error

	for _, token := range tokens {
		sendErr := c.provider.Send(ctx, ports.PushProviderMessage{
			NotificationID: message.NotificationID,
			RecipientID:    message.RecipientID,
			Token:          token.Token,
			Template:       message.Template,
			Body:           body,
		})
		if sendErr == nil {
			return nil
		}

		switch {
		case errors.Is(sendErr, domain.ErrDeviceUnregistered):
			// Токен больше не действует: отзываем и пробуем следующий.
			c.revoke(ctx, token, message)
			lastBusiness = sendErr

		case errors.Is(sendErr, domain.ErrPushProviderRejected):
			lastBusiness = sendErr

		default:
			lastInfrastructure = sendErr
		}
	}

	// Инфраструктурный сбой важнее бизнес-отказа: повтор может доставить
	// сообщение через другой токен.
	if lastInfrastructure != nil {
		return lastInfrastructure
	}
	if lastBusiness != nil {
		return lastBusiness
	}

	return domain.ErrPushTokenMissing
}

// revoke отзывает токен, который провайдер считает недействительным.
func (c *Channel) revoke(ctx context.Context, token domain.DeviceToken, message ports.ChannelMessage) {
	if _, _, err := c.tokens.RevokeByToken(ctx, c.queries, token.Token, c.now()); err != nil {
		c.logger.WarnContext(ctx, "Отозванный провайдером токен не отмечен.",
			slog.Int64(observability.FieldNotificationID, message.NotificationID.Int64()),
			slog.String(observability.FieldChannel, domain.ChannelPush.String()),
			slog.String(observability.FieldErrorCode, domain.ErrorCodeSendFailed.String()))

		return
	}

	// В журнал идут только отпечаток и платформа: полный токен не пишется.
	c.logger.InfoContext(ctx, "Токен устройства отозван провайдером push.",
		slog.Int64(observability.FieldNotificationID, message.NotificationID.Int64()),
		slog.Int64(observability.FieldRecipientID, message.RecipientID.Int64()),
		slog.String(observability.FieldChannel, domain.ChannelPush.String()),
		slog.String(observability.FieldErrorCode, domain.ErrorCodeDeviceUnregistered.String()))
}

// now возвращает текущий момент: часы могут быть не заданы в проверках.
func (c *Channel) now() time.Time {
	if c.clock == nil {
		return time.Now()
	}

	return c.clock.Now()
}

// pushBody собирает текст push из тела и строки трекинга.
func pushBody(content ports.ChannelText) string {
	return strings.TrimSpace(strings.Join([]string{
		strings.TrimSpace(content.Body),
		strings.TrimSpace(content.Subject),
	}, " "))
}
