package sending

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// FallbackPlanner выбирает следующий доступный канал цепочки.
//
// Реализация живёт в сценарии настроек: она знает порядок каналов
// из конфигурации и заранее известную доступность получателя.
type FallbackPlanner interface {
	NextChannel(ctx context.Context, q ports.Querier, notification domain.Notification) (domain.Channel, bool, error)
}

// FallbackOptions — замещение недоступного канала следующим.
//
// Замещение запускает только детерминированный отказ: инфраструктурный сбой
// лечится повтором, иначе письмо подменило бы сообщение в мессенджере.
type FallbackOptions struct {
	// DepthLimit — предел числа строк цепочки.
	DepthLimit int
	// Codes — коды причин, после которых создаётся строка следующего канала.
	Codes []domain.ErrorCode
	// Planner — выбор следующего доступного канала.
	Planner FallbackPlanner
	// Dedup — ключ «событие — получатель — канал»: второго сообщения нет.
	Dedup ports.DedupRepository
}

// configured сообщает, что замещение настроено.
func (f FallbackOptions) configured() bool {
	return f.Planner != nil && f.Dedup != nil && f.DepthLimit > 1 && len(f.Codes) > 0
}

// allowsCode сообщает, что отказ с кодом запускает замещение.
func (f FallbackOptions) allowsCode(code domain.ErrorCode) bool {
	if code == "" {
		return false
	}

	for _, candidate := range f.Codes {
		if candidate == code {
			return true
		}
	}

	return false
}

// fallbackTarget — запланированная строка следующего канала.
type fallbackTarget struct {
	channel domain.Channel
}

// planFallback решает, нужна ли строка следующего канала.
//
// Глубина считается по ссылкам «замещён из», отдельной колонки нет.
func (s *Scenario) planFallback(ctx context.Context, notification domain.Notification, code domain.ErrorCode) (*fallbackTarget, error) {
	if !s.fallback.configured() || !s.fallback.allowsCode(code) {
		return nil, nil
	}

	depth, err := s.chainDepth(ctx, notification)
	if err != nil {
		return nil, err
	}

	chain, err := domain.NewFallbackChain(notification.FallbackFrom, depth, s.fallback.DepthLimit)
	if err != nil {
		return nil, err
	}
	if chain.Depth()+1 >= chain.Limit() {
		// Предел глубины достигнут: цепочка дальше не растёт.
		return nil, nil
	}

	channel, ok, err := s.fallback.Planner.NextChannel(ctx, s.queries, notification)
	if err != nil {
		return nil, err
	}
	if !ok {
		// Конец цепочки: исходная строка остаётся в отказе.
		return nil, nil
	}

	return &fallbackTarget{channel: channel}, nil
}

// chainDepth считает число ссылок замещения до исходной строки.
func (s *Scenario) chainDepth(ctx context.Context, notification domain.Notification) (int, error) {
	depth := 0
	parent := notification.FallbackFrom

	for parent != nil && depth <= s.fallback.DepthLimit {
		previous, err := s.notifications.FindByID(ctx, s.queries, *parent)
		if err != nil {
			return 0, err
		}
		depth++
		parent = previous.FallbackFrom
	}

	return depth, nil
}

// createFallback создаёт строку следующего канала в транзакции отказа.
func (s *Scenario) createFallback(ctx context.Context, tx ports.Tx, failed domain.Notification, channel domain.Channel, now time.Time) error {
	template, err := domain.TemplateFor(failed.EventType, channel)
	if err != nil {
		// Канал без шаблона замещать нечем.
		return nil
	}

	claimed, err := s.fallback.Dedup.Claim(ctx, tx, failed.EventID, failed.RecipientID, channel, nil)
	if err != nil {
		return err
	}
	if !claimed {
		// Ключ канала уже захвачен: второго сообщения в канал не будет.
		return nil
	}

	parentID := failed.ID
	next, err := domain.NewNotification(domain.NotificationInput{
		EventID:       failed.EventID,
		CorrelationID: failed.CorrelationID,
		EventType:     failed.EventType,
		OrderID:       failed.OrderID,
		TrackingCode:  failed.TrackingCode,
		RecipientID:   failed.RecipientID,
		Role:          failed.Role,
		Channel:       channel,
		Template:      template,
		Critical:      failed.Critical,
		FallbackFrom:  &parentID,
	})
	if err != nil {
		return err
	}

	saved, err := s.notifications.Insert(ctx, tx, next)
	if err != nil {
		if errors.Is(err, ports.ErrAlreadyExists) {
			return nil
		}
		return err
	}

	s.logger.InfoContext(ctx, "Канал уведомления заменён следующим.",
		slog.Int64(observability.FieldNotificationID, saved.ID.Int64()),
		slog.String(observability.FieldEventID, string(failed.EventID)),
		slog.Int64(observability.FieldRecipientID, failed.RecipientID.Int64()),
		slog.String(observability.FieldChannel, channel.String()),
		slog.String(observability.FieldCorrelationID, failed.CorrelationID),
		slog.String(observability.FieldStatus, domain.NotificationStatusCreated.String()))

	return nil
}
