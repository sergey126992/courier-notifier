package domain

import (
	"fmt"
	"strings"
)

// NotificationID — идентификатор записи журнала уведомлений.
type NotificationID int64

// NewNotificationID проверяет и создаёт идентификатор уведомления.
func NewNotificationID(value int64) (NotificationID, error) {
	if value <= 0 {
		return 0, fmt.Errorf("%w: идентификатор уведомления %d", ErrInvalidValue, value)
	}
	return NotificationID(value), nil
}

// Valid сообщает, что идентификатор задан.
func (id NotificationID) Valid() bool { return id > 0 }

// Int64 возвращает числовое значение идентификатора.
func (id NotificationID) Int64() int64 { return int64(id) }

// AttemptID — идентификатор попытки отправки.
type AttemptID int64

// NewAttemptID проверяет и создаёт идентификатор попытки.
func NewAttemptID(value int64) (AttemptID, error) {
	if value <= 0 {
		return 0, fmt.Errorf("%w: идентификатор попытки %d", ErrInvalidValue, value)
	}
	return AttemptID(value), nil
}

// Valid сообщает, что идентификатор задан.
func (id AttemptID) Valid() bool { return id > 0 }

// Int64 возвращает числовое значение идентификатора.
func (id AttemptID) Int64() int64 { return int64(id) }

// RecipientID — идентификатор получателя уведомления.
type RecipientID int64

// NewRecipientID проверяет и создаёт идентификатор получателя.
func NewRecipientID(value int64) (RecipientID, error) {
	if value <= 0 {
		return 0, fmt.Errorf("%w: идентификатор получателя %d", ErrInvalidValue, value)
	}
	return RecipientID(value), nil
}

// Valid сообщает, что идентификатор задан.
func (id RecipientID) Valid() bool { return id > 0 }

// Int64 возвращает числовое значение идентификатора.
func (id RecipientID) Int64() int64 { return int64(id) }

// DlqID — идентификатор записи очереди необработанных сообщений.
type DlqID int64

// NewDlqID проверяет и создаёт идентификатор записи DLQ.
func NewDlqID(value int64) (DlqID, error) {
	if value <= 0 {
		return 0, fmt.Errorf("%w: идентификатор DLQ %d", ErrInvalidValue, value)
	}
	return DlqID(value), nil
}

// Valid сообщает, что идентификатор задан.
func (id DlqID) Valid() bool { return id > 0 }

// Int64 возвращает числовое значение идентификатора.
func (id DlqID) Int64() int64 { return int64(id) }

// OrderID — идентификатор заказа из события.
type OrderID string

// NewOrderID проверяет и создаёт идентификатор заказа.
func NewOrderID(value string) (OrderID, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("%w: пустой идентификатор заказа", ErrInvalidValue)
	}
	return OrderID(trimmed), nil
}

// Valid сообщает, что идентификатор задан.
func (id OrderID) Valid() bool { return id != "" }

// EventID — идентификатор входящего события.
type EventID string

// NewEventID проверяет и создаёт идентификатор события.
func NewEventID(value string) (EventID, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("%w: пустой идентификатор события", ErrInvalidValue)
	}
	return EventID(trimmed), nil
}

// Valid сообщает, что идентификатор задан.
func (id EventID) Valid() bool { return id != "" }

// TrackingCode — публичный код отслеживания заказа.
type TrackingCode string

// NewTrackingCode проверяет и создаёт код отслеживания.
func NewTrackingCode(value string) (TrackingCode, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("%w: пустой код отслеживания", ErrInvalidValue)
	}
	return TrackingCode(trimmed), nil
}

// Valid сообщает, что код задан.
func (code TrackingCode) Valid() bool { return code != "" }
