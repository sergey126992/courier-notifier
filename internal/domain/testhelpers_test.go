package domain

import (
	"testing"
	"time"
)

// fixedRand — фиксированный источник случайности для тестов.
type fixedRand struct {
	value float64
}

func (r fixedRand) Float64() float64 { return r.value }

func baseNotificationInput() NotificationInput {
	return NotificationInput{
		EventID:      EventID("evt-1"),
		EventType:    EventTypeOrderCreated,
		OrderID:      OrderID("101"),
		TrackingCode: TrackingCode("TRK-101"),
		RecipientID:  RecipientID(10),
		Role:         RecipientRoleSender,
		Channel:      ChannelEmail,
		Template:     TemplateOrderCreatedEmail,
	}
}

func baseNotification(t *testing.T) Notification {
	t.Helper()

	notification, err := NewNotification(baseNotificationInput())
	if err != nil {
		t.Fatalf("не удалось создать уведомление: %v", err)
	}
	return notification
}

func mustApply(t *testing.T, action func() (Notification, error)) Notification {
	t.Helper()

	notification, err := action()
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	return notification
}

func notificationInStatus(t *testing.T, status NotificationStatus) Notification {
	t.Helper()

	notification := baseNotification(t)
	at := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)

	switch status {
	case NotificationStatusCreated:
		return notification
	case NotificationStatusQueued:
		return mustApply(t, notification.Take)
	case NotificationStatusSent:
		notification = mustApply(t, notification.Take)
		return mustApply(t, func() (Notification, error) { return notification.MarkSent(at) })
	case NotificationStatusError:
		notification = mustApply(t, notification.Take)
		return mustApply(t, func() (Notification, error) { return notification.MarkError(at) })
	case NotificationStatusFailed:
		notification = mustApply(t, notification.Take)
		return mustApply(t, func() (Notification, error) { return notification.Fail(ErrorCodeSendFailed) })
	default:
		t.Fatalf("неизвестное состояние %q", status)
		return Notification{}
	}
}

func mustQuietHours(t *testing.T, from, to, timezone string) QuietHours {
	t.Helper()

	quietHours, err := NewQuietHours(from, to, timezone)
	if err != nil {
		t.Fatalf("не удалось создать тихие часы: %v", err)
	}
	return quietHours
}
