package domain

import (
	"fmt"
	"time"
)

// Notification — запись журнала уведомлений.
type Notification struct {
	ID            NotificationID
	EventID       EventID
	CorrelationID string
	EventType     EventType
	OrderID       OrderID
	TrackingCode  TrackingCode
	RecipientID   RecipientID
	Role          RecipientRole
	Channel       Channel
	Template      Template
	Status        NotificationStatus
	Attempts      int
	LastErrorCode ErrorCode
	SentAt        *time.Time
	NextAttemptAt *time.Time
	DeferredUntil *time.Time
	Critical      bool
	FallbackFrom  *NotificationID
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// NotificationInput — обязательные поля нового уведомления.
type NotificationInput struct {
	EventID       EventID
	CorrelationID string
	EventType     EventType
	OrderID       OrderID
	TrackingCode  TrackingCode
	RecipientID   RecipientID
	Role          RecipientRole
	Channel       Channel
	Template      Template
	Critical      bool
	FallbackFrom  *NotificationID
	DeferredUntil *time.Time
}

// NewNotification проверяет и создаёт уведомление в состоянии «создано».
func NewNotification(input NotificationInput) (Notification, error) {
	if !input.EventID.Valid() {
		return Notification{}, fmt.Errorf("%w: идентификатор события", ErrInvalidValue)
	}
	if !input.EventType.Valid() {
		return Notification{}, fmt.Errorf("%w: тип события %q", ErrInvalidValue, input.EventType)
	}
	if !input.OrderID.Valid() {
		return Notification{}, fmt.Errorf("%w: идентификатор заказа", ErrInvalidValue)
	}
	if !input.TrackingCode.Valid() {
		return Notification{}, fmt.Errorf("%w: код отслеживания", ErrInvalidValue)
	}
	if !input.RecipientID.Valid() {
		return Notification{}, fmt.Errorf("%w: идентификатор получателя", ErrInvalidValue)
	}
	if !input.Role.Valid() {
		return Notification{}, fmt.Errorf("%w: роль получателя %q", ErrInvalidValue, input.Role)
	}
	if !input.Channel.Valid() {
		return Notification{}, fmt.Errorf("%w: канал доставки %q", ErrInvalidValue, input.Channel)
	}
	if !input.Template.Valid() {
		return Notification{}, fmt.Errorf("%w: шаблон %q", ErrInvalidValue, input.Template)
	}
	if input.Template.EventType() != input.EventType || input.Template.Channel() != input.Channel {
		return Notification{}, fmt.Errorf("%w: шаблон %q не соответствует паре %s/%s", ErrInvalidValue, input.Template, input.EventType, input.Channel)
	}

	return Notification{
		EventID:       input.EventID,
		CorrelationID: input.CorrelationID,
		EventType:     input.EventType,
		OrderID:       input.OrderID,
		TrackingCode:  input.TrackingCode,
		RecipientID:   input.RecipientID,
		Role:          input.Role,
		Channel:       input.Channel,
		Template:      input.Template,
		Status:        NotificationStatusCreated,
		Critical:      input.Critical,
		FallbackFrom:  input.FallbackFrom,
		DeferredUntil: input.DeferredUntil,
	}, nil
}

// NewFailedNotification создаёт строку журнала, которой некуда отправлять.
//
// Каналы выбраны, но ни один не доступен заранее: строка фиксируется сразу
// в терминальном состоянии отказа, повторов не назначается.
func NewFailedNotification(input NotificationInput, code ErrorCode) (Notification, error) {
	notification, err := NewNotification(input)
	if err != nil {
		return Notification{}, err
	}
	if !code.Valid() {
		return Notification{}, fmt.Errorf("%w: код причины %q", ErrInvalidValue, code)
	}

	notification.Status = NotificationStatusFailed
	notification.LastErrorCode = code
	return notification, nil
}

// Take берёт уведомление в работу и увеличивает номер попытки.
func (n Notification) Take() (Notification, error) {
	if n.Status != NotificationStatusCreated && n.Status != NotificationStatusError {
		return n, n.invalidTransition("взять в работу")
	}

	n.Status = NotificationStatusQueued
	n.Attempts++
	n.NextAttemptAt = nil
	return n, nil
}

// MarkSent отмечает успешную отправку.
func (n Notification) MarkSent(at time.Time) (Notification, error) {
	if n.Status != NotificationStatusQueued {
		return n, n.invalidTransition("отметить отправленным")
	}
	if at.IsZero() {
		return n, fmt.Errorf("%w: момент отправки", ErrInvalidValue)
	}

	n.Status = NotificationStatusSent
	n.SentAt = &at
	n.NextAttemptAt = nil
	n.LastErrorCode = ""
	return n, nil
}

// MarkError отмечает инфраструктурную ошибку и назначает момент повтора.
func (n Notification) MarkError(nextAttemptAt time.Time) (Notification, error) {
	if n.Status != NotificationStatusQueued {
		return n, n.invalidTransition("отметить ошибкой")
	}
	if nextAttemptAt.IsZero() {
		return n, fmt.Errorf("%w: момент повтора", ErrInvalidValue)
	}

	n.Status = NotificationStatusError
	n.NextAttemptAt = &nextAttemptAt
	return n, nil
}

// Fail переводит уведомление в терминальное состояние отказа.
func (n Notification) Fail(code ErrorCode) (Notification, error) {
	if n.Status != NotificationStatusQueued && n.Status != NotificationStatusError {
		return n, n.invalidTransition("отказать")
	}
	if !code.Valid() {
		return n, fmt.Errorf("%w: код причины %q", ErrInvalidValue, code)
	}

	n.Status = NotificationStatusFailed
	n.LastErrorCode = code
	n.NextAttemptAt = nil
	return n, nil
}

// RetryManually возвращает отказанное уведомление в работу.
//
// Счётчик попыток не сбрасывается: история попыток остаётся правдивой.
// Попытка из состояния «отправлено» — отдельная ошибка уже отправленного.
func (n Notification) RetryManually(at time.Time) (Notification, error) {
	if n.Status == NotificationStatusSent {
		return n, fmt.Errorf("%w: ручной повтор после отправки", ErrAlreadySent)
	}
	if n.Status != NotificationStatusFailed {
		return n, n.invalidTransition("повторить вручную")
	}
	if at.IsZero() {
		return n, fmt.Errorf("%w: момент повтора", ErrInvalidValue)
	}

	n.Status = NotificationStatusError
	n.NextAttemptAt = &at
	n.LastErrorCode = ""
	return n, nil
}

func (n Notification) invalidTransition(action string) error {
	return fmt.Errorf("%w: %s из состояния %s", ErrInvalidTransition, action, n.Status)
}
