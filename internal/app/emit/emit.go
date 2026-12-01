// Package emit собирает конверт события для ручной публикации.
//
// Утилита нужна проверкам и нагрузочным прогонам: событие публикуется в
// общий обмен через существующий публикатор, в базу сервиса ничего не пишется.
// Персональные данные (адрес в событии контактов) в журнал не попадают.
package emit

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// SchemaVersion — версия конверта событий публикации.
const SchemaVersion = "v1"

// aggregateByEventType — владелец агрегата для каждого типа события.
//
// Набор ограничен типами, для которых есть общая JSON Schema: у
// order.cancelled схемы нет, поэтому утилита его не публикует — иначе
// потребитель отверг бы конверт как неизвестный контракт.
var aggregateByEventType = map[domain.EventType]string{
	domain.EventTypeOrderCreated:       "order",
	domain.EventTypeOrderAssigned:      "order",
	domain.EventTypeOrderPickedUp:      "order",
	domain.EventTypeOrderDelivered:     "order",
	domain.EventTypeOrderFailed:        "order",
	domain.EventTypeUserContactChanged: "user",
}

// statusByEventType — состояние заказа в payload события.
var statusByEventType = map[domain.EventType]string{
	domain.EventTypeOrderCreated:   "created",
	domain.EventTypeOrderAssigned:  "assigned",
	domain.EventTypeOrderPickedUp:  "picked_up",
	domain.EventTypeOrderDelivered: "delivered",
	domain.EventTypeOrderFailed:    "failed",
}

// Request — параметры события для публикации.
type Request struct {
	// EventType — тип события в нотации dot.case.
	EventType string
	// OrderID — номер заказа; для события контактов не используется.
	OrderID int64
	// SenderID — отправитель заказа.
	SenderID int64
	// CourierID — курьер; обязателен для событий с назначением.
	CourierID int64
	// UserID — пользователь события контактов.
	UserID int64
	// Email — адрес в событии контактов; в журнал не пишется.
	Email string
	// TrackingCode — код отслеживания; пусто — строится из номера заказа.
	TrackingCode string
	// Locale — язык события; пусто — язык по умолчанию.
	Locale string
	// EventID — идентификатор события; пусто — создаётся.
	EventID string
	// MessageID — идентификатор сообщения; пусто — равен идентификатору события.
	MessageID string
	// CorrelationID — сквозной идентификатор; пусто — создаётся.
	CorrelationID string
	// OccurredAt — момент события; пусто — текущий момент.
	OccurredAt time.Time
	// Now подменяет часы в проверках.
	Now func() time.Time
}

// envelope — конверт события v1.
type envelope struct {
	MessageID     string    `json:"message_id"`
	EventType     string    `json:"event_type"`
	SchemaVersion string    `json:"schema_version"`
	AggregateType string    `json:"aggregate_type"`
	AggregateID   int64     `json:"aggregate_id"`
	CorrelationID string    `json:"correlation_id,omitempty"`
	OccurredAt    string    `json:"occurred_at"`
	Payload       eventBody `json:"payload"`
}

// eventBody — payload события заказа или контактов.
type eventBody struct {
	EventID      string `json:"event_id"`
	OrderID      int64  `json:"order_id,omitempty"`
	TrackingCode string `json:"tracking_code,omitempty"`
	SenderID     int64  `json:"sender_id,omitempty"`
	CourierID    int64  `json:"courier_id,omitempty"`
	AssignmentID int64  `json:"assignment_id,omitempty"`
	UserID       int64  `json:"user_id,omitempty"`
	Email        string `json:"email,omitempty"`
	Status       string `json:"status,omitempty"`
	OccurredAt   string `json:"occurred_at"`
	Locale       string `json:"locale"`
}

// Build собирает событие для публикации.
//
// Неверные параметры — ошибка вызывающего: событие с нарушениями контракта
// не публикуется, чтобы не наполнять очередь отказов мусором.
func Build(request Request) (ports.Event, error) {
	eventType := domain.EventType(request.EventType)
	if _, err := domain.ParseEventType(request.EventType); err != nil {
		return ports.Event{}, fmt.Errorf("неизвестный тип события %q", request.EventType)
	}

	aggregateType, ok := aggregateByEventType[eventType]
	if !ok {
		return ports.Event{}, fmt.Errorf("тип события %q не публикуется утилитой: нет общей схемы конверта", request.EventType)
	}

	now := request.Now
	if now == nil {
		now = time.Now
	}

	occurredAt := request.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = now().UTC()
	}

	eventID := request.EventID
	if eventID == "" {
		generated, err := newUUID()
		if err != nil {
			return ports.Event{}, err
		}
		eventID = generated
	}

	messageID := request.MessageID
	if messageID == "" {
		messageID = eventID
	}

	correlationID := request.CorrelationID
	if correlationID == "" {
		correlationID = "emit-" + eventID
	}

	locale := request.Locale
	if locale == "" {
		locale = domain.DefaultLocale().String()
	}

	body := eventBody{
		EventID:    eventID,
		OccurredAt: occurredAt.UTC().Format(time.RFC3339),
		Locale:     locale,
		Status:     statusByEventType[eventType],
	}

	aggregateID := request.OrderID

	switch eventType {
	case domain.EventTypeUserContactChanged:
		if request.UserID < 1 {
			return ports.Event{}, fmt.Errorf("для события контактов нужен --user-id")
		}
		if request.Email == "" {
			return ports.Event{}, fmt.Errorf("для события контактов нужен --email")
		}

		body.UserID = request.UserID
		body.Email = request.Email
		aggregateID = request.UserID
	default:
		if request.OrderID < 1 {
			return ports.Event{}, fmt.Errorf("для события заказа нужен --order-id")
		}
		if request.SenderID < 1 {
			return ports.Event{}, fmt.Errorf("для события заказа нужен --sender-id")
		}

		body.OrderID = request.OrderID
		body.SenderID = request.SenderID
		body.TrackingCode = request.TrackingCode
		if body.TrackingCode == "" {
			body.TrackingCode = fmt.Sprintf("KRG-%d", request.OrderID)
		}

		if needsCourier(eventType) {
			if request.CourierID < 1 {
				return ports.Event{}, fmt.Errorf("для события %q нужен --courier-id", request.EventType)
			}

			body.CourierID = request.CourierID
			body.AssignmentID = request.OrderID + request.CourierID
		}
	}

	envelopeBody, err := json.Marshal(envelope{
		MessageID:     messageID,
		EventType:     request.EventType,
		SchemaVersion: SchemaVersion,
		AggregateType: aggregateType,
		AggregateID:   aggregateID,
		CorrelationID: correlationID,
		OccurredAt:    body.OccurredAt,
		Payload:       body,
	})
	if err != nil {
		return ports.Event{}, fmt.Errorf("конверт события не собран")
	}

	return ports.Event{
		MessageID:     messageID,
		EventType:     request.EventType,
		SchemaVersion: SchemaVersion,
		CorrelationID: correlationID,
		OccurredAt:    occurredAt.UTC(),
		Body:          envelopeBody,
	}, nil
}

// needsCourier сообщает, что событие описывает назначенного курьера.
func needsCourier(eventType domain.EventType) bool {
	switch eventType {
	case domain.EventTypeOrderAssigned, domain.EventTypeOrderPickedUp,
		domain.EventTypeOrderDelivered, domain.EventTypeOrderFailed:
		return true
	default:
		return false
	}
}

// newUUID создаёт идентификатор события.
func newUUID() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("идентификатор события не создан")
	}

	buffer[6] = (buffer[6] & 0x0f) | 0x40
	buffer[8] = (buffer[8] & 0x3f) | 0x80

	return fmt.Sprintf("%x-%x-%x-%x-%x", buffer[0:4], buffer[4:6], buffer[6:8], buffer[8:10], buffer[10:16]), nil
}
