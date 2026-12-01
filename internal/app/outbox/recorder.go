// Package outbox содержит запись обратных событий и их публикацию.
//
// Событие о результате доставки фиксируется вместе со статусом уведомления,
// а публикуется отдельным проходом: недоступный брокер не отменяет отправку.
package outbox

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Типы обратных событий и версия контракта.
const (
	// EventSent — успешная отправка уведомления.
	EventSent = "notification.sent"
	// EventFailed — окончательный отказ.
	EventFailed = "notification.failed"
	// SchemaVersion — версия контракта обратных событий.
	SchemaVersion = "v1"
	// AggregateType — владелец агрегата в конверте.
	AggregateType = "notification"
	// defaultFailedCode — код причины отказа по умолчанию.
	defaultFailedCode = "NOTIFICATION_SEND_FAILED"
)

// Recorder пишет обратное событие в транзакции итога попытки.
type Recorder struct {
	events  ports.OutboxRepository
	logger  *slog.Logger
	enabled bool
}

// RecorderOption — настройка писателя обратных событий.
type RecorderOption func(*Recorder)

// WithoutPublishing переводит писатель в теневой режим: события не записываются,
// потому что статус отправляет активный сервис.
func WithoutPublishing() RecorderOption {
	return func(r *Recorder) { r.enabled = false }
}

// NewRecorder создаёт писатель обратных событий.
func NewRecorder(events ports.OutboxRepository, logger *slog.Logger, options ...RecorderOption) *Recorder {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	recorder := &Recorder{events: events, logger: logger, enabled: true}
	for _, option := range options {
		option(recorder)
	}

	return recorder
}

// Record фиксирует событие для терминального статуса.
func (r *Recorder) Record(ctx context.Context, tx ports.Tx, result sending.AttemptResult) error {
	if !r.enabled {
		// Теневой режим: обратные события не записываются.
		return nil
	}
	if !result.Status.IsTerminal() {
		return nil
	}

	notification := result.Notification

	orderID, ok := orderIDValue(notification.OrderID)
	if !ok {
		// Событие заказа всегда несёт заказ: нарушение инварианта не откатывает
		// статус, причина пишется техническим полем без персональных данных.
		r.logger.WarnContext(ctx, "Обратное событие не создано: у уведомления нет заказа.",
			slog.Int64(observability.FieldNotificationID, notification.ID.Int64()),
			slog.String(observability.FieldChannel, notification.Channel.String()),
			slog.String(observability.FieldErrorCode, domain.ErrorCodeProgram.String()))
		return nil
	}

	correlationID := notification.CorrelationID
	if correlationID == "" {
		correlationID = string(notification.EventID)
	}

	status := "sent"
	eventType := EventSent
	payload := eventPayload{
		EventID:        string(notification.EventID),
		NotificationID: notification.ID.Int64(),
		OrderID:        orderID,
		RecipientID:    notification.RecipientID.Int64(),
		Channel:        notification.Channel.String(),
		Status:         status,
		Attempt:        result.Attempt,
		OccurredAt:     result.At.UTC().Format(time.RFC3339),
		CorrelationID:  correlationID,
	}

	if result.Status == domain.NotificationStatusFailed {
		status = "failed"
		eventType = EventFailed
		payload.Status = status
		payload.ErrorCode = defaultFailedCode
		if result.Code != "" {
			payload.ErrorCode = result.Code.String()
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	_, err = r.events.Insert(ctx, tx, ports.OutboxRecord{
		EventType:     eventType,
		SchemaVersion: SchemaVersion,
		AggregateType: AggregateType,
		AggregateID:   notification.ID.Int64(),
		Payload:       body,
		CorrelationID: &correlationID,
		AvailableAt:   result.At,
	})
	return err
}

// eventPayload — нагрузка обратного события без персональных данных.
type eventPayload struct {
	EventID        string `json:"event_id"`
	NotificationID int64  `json:"notification_id"`
	OrderID        int64  `json:"order_id"`
	RecipientID    int64  `json:"recipient_id"`
	Channel        string `json:"channel"`
	Status         string `json:"status"`
	Attempt        int    `json:"attempt"`
	OccurredAt     string `json:"occurred_at"`
	CorrelationID  string `json:"correlation_id"`
	ErrorCode      string `json:"error_code,omitempty"`
}

// orderIDValue переводит номер заказа в число.
func orderIDValue(orderID domain.OrderID) (int64, bool) {
	value, err := strconv.ParseInt(string(orderID), 10, 64)
	if err != nil || value < 1 {
		return 0, false
	}
	return value, true
}
