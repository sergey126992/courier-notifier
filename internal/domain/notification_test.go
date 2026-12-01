package domain

import (
	"errors"
	"testing"
	"time"
)

func TestNewNotification(t *testing.T) {
	t.Parallel()

	fallback := NotificationID(5)
	input := baseNotificationInput()
	input.Critical = true
	input.FallbackFrom = &fallback

	notification, err := NewNotification(input)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if notification.Status != NotificationStatusCreated || notification.Attempts != 0 {
		t.Errorf("новое уведомление должно быть created без попыток: %+v", notification)
	}
	if !notification.Critical || notification.FallbackFrom == nil || *notification.FallbackFrom != fallback {
		t.Errorf("признаки уведомления потеряны: %+v", notification)
	}

	cases := []struct {
		name   string
		mutate func(*NotificationInput)
	}{
		{"пустой идентификатор события", func(input *NotificationInput) { input.EventID = "" }},
		{"неизвестный тип события", func(input *NotificationInput) { input.EventType = "order.unknown" }},
		{"пустой идентификатор заказа", func(input *NotificationInput) { input.OrderID = "" }},
		{"пустой код отслеживания", func(input *NotificationInput) { input.TrackingCode = "" }},
		{"нулевой получатель", func(input *NotificationInput) { input.RecipientID = 0 }},
		{"неизвестная роль", func(input *NotificationInput) { input.Role = "operator" }},
		{"неизвестный канал", func(input *NotificationInput) { input.Channel = "sms" }},
		{"неизвестный шаблон", func(input *NotificationInput) { input.Template = "unknown" }},
		{"шаблон другой пары", func(input *NotificationInput) { input.Template = TemplateOrderCreatedTelegram }},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			invalid := baseNotificationInput()
			testCase.mutate(&invalid)
			if _, err := NewNotification(invalid); !errors.Is(err, ErrInvalidValue) {
				t.Errorf("ожидалась ошибка значения, получено: %v", err)
			}
		})
	}
}

func TestNotificationTransitions(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)
	statuses := []NotificationStatus{
		NotificationStatusCreated,
		NotificationStatusQueued,
		NotificationStatusSent,
		NotificationStatusError,
		NotificationStatusFailed,
	}

	type action struct {
		name    string
		apply   func(Notification) (Notification, error)
		allowed map[NotificationStatus]NotificationStatus
		special map[NotificationStatus]error
	}

	actions := []action{
		{
			name:  "Take",
			apply: func(notification Notification) (Notification, error) { return notification.Take() },
			allowed: map[NotificationStatus]NotificationStatus{
				NotificationStatusCreated: NotificationStatusQueued,
				NotificationStatusError:   NotificationStatusQueued,
			},
		},
		{
			name:  "MarkSent",
			apply: func(notification Notification) (Notification, error) { return notification.MarkSent(at) },
			allowed: map[NotificationStatus]NotificationStatus{
				NotificationStatusQueued: NotificationStatusSent,
			},
		},
		{
			name:  "MarkError",
			apply: func(notification Notification) (Notification, error) { return notification.MarkError(at) },
			allowed: map[NotificationStatus]NotificationStatus{
				NotificationStatusQueued: NotificationStatusError,
			},
		},
		{
			name:  "Fail",
			apply: func(notification Notification) (Notification, error) { return notification.Fail(ErrorCodeSendFailed) },
			allowed: map[NotificationStatus]NotificationStatus{
				NotificationStatusQueued: NotificationStatusFailed,
				NotificationStatusError:  NotificationStatusFailed,
			},
		},
		{
			name:  "RetryManually",
			apply: func(notification Notification) (Notification, error) { return notification.RetryManually(at) },
			allowed: map[NotificationStatus]NotificationStatus{
				NotificationStatusFailed: NotificationStatusError,
			},
			special: map[NotificationStatus]error{
				NotificationStatusSent: ErrAlreadySent,
			},
		},
	}

	for _, status := range statuses {
		for _, currentAction := range actions {
			t.Run(status.String()+"/"+currentAction.name, func(t *testing.T) {
				t.Parallel()

				result, err := currentAction.apply(notificationInStatus(t, status))
				expected, allowed := currentAction.allowed[status]
				if allowed {
					if err != nil {
						t.Fatalf("переход должен быть разрешён: %v", err)
					}
					if result.Status != expected {
						t.Errorf("состояние = %q, ожидалось %q", result.Status, expected)
					}
					return
				}

				if err == nil {
					t.Fatalf("переход из %q действием %q должен быть запрещён", status, currentAction.name)
				}
				if expectedErr, ok := currentAction.special[status]; ok {
					if !errors.Is(err, expectedErr) {
						t.Errorf("ожидалась ошибка %v, получено %v", expectedErr, err)
					}
					return
				}
				if !errors.Is(err, ErrInvalidTransition) {
					t.Errorf("ожидалась ошибка перехода, получено %v", err)
				}
			})
		}
	}
}

func TestNotificationTransitionEffects(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)
	later := at.Add(10 * time.Minute)

	queued := mustApply(t, baseNotification(t).Take)
	if queued.Attempts != 1 || queued.Status != NotificationStatusQueued {
		t.Errorf("Take должен начать попытку: %+v", queued)
	}

	sent := mustApply(t, func() (Notification, error) { return queued.MarkSent(at) })
	if sent.SentAt == nil || !sent.SentAt.Equal(at) || sent.NextAttemptAt != nil || sent.LastErrorCode != "" {
		t.Errorf("MarkSent заполнил поля неверно: %+v", sent)
	}

	failedAttempt := mustApply(t, func() (Notification, error) { return queued.MarkError(later) })
	if failedAttempt.NextAttemptAt == nil || !failedAttempt.NextAttemptAt.Equal(later) {
		t.Errorf("MarkError не назначил момент повтора: %+v", failedAttempt)
	}

	failed := mustApply(t, func() (Notification, error) { return failedAttempt.Fail(ErrorCodeSendFailed) })
	if failed.Status != NotificationStatusFailed || failed.LastErrorCode != ErrorCodeSendFailed || failed.NextAttemptAt != nil {
		t.Errorf("Fail заполнил поля неверно: %+v", failed)
	}

	retried := mustApply(t, func() (Notification, error) { return failed.RetryManually(at) })
	if retried.Status != NotificationStatusError || retried.Attempts != failed.Attempts || retried.LastErrorCode != "" {
		t.Errorf("RetryManually заполнил поля неверно: %+v", retried)
	}
	if retried.NextAttemptAt == nil || !retried.NextAttemptAt.Equal(at) {
		t.Errorf("RetryManually не назначил момент повтора: %+v", retried)
	}

	retaken := mustApply(t, retried.Take)
	if retaken.Status != NotificationStatusQueued || retaken.Attempts != retried.Attempts+1 {
		t.Errorf("Take после ручного повтора должен увеличить счётчик: %+v", retaken)
	}

	if _, err := queued.MarkSent(time.Time{}); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("нулевой момент отправки должен отклоняться: %v", err)
	}
	if _, err := queued.MarkError(time.Time{}); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("нулевой момент повтора должен отклоняться: %v", err)
	}
	if _, err := failed.RetryManually(time.Time{}); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("нулевой момент ручного повтора должен отклоняться: %v", err)
	}
	if _, err := failedAttempt.Fail(""); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("пустой код причины должен отклоняться: %v", err)
	}
}

func TestRetryFromSentHasAlreadySentCode(t *testing.T) {
	t.Parallel()

	sent := notificationInStatus(t, NotificationStatusSent)
	_, err := sent.RetryManually(time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC))
	if !errors.Is(err, ErrAlreadySent) {
		t.Fatalf("ожидалась ошибка уже отправленного: %v", err)
	}
	_, code, decision := Classify(err)
	if code != ErrorCodeAlreadySent || decision != DecisionSkip {
		t.Errorf("классификация = %q/%q", code, decision)
	}
}

func TestNewAttempt(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)
	attempt, err := NewAttempt(1, AttemptClassInfrastructure, ErrorCodeSendFailed, "  smtp timeout for user@example.com  ", "  ETIMEDOUT  ", at)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if attempt.Number != 1 || attempt.Class != AttemptClassInfrastructure || attempt.Code != ErrorCodeSendFailed {
		t.Errorf("попытка заполнена неверно: %+v", attempt)
	}
	if attempt.ProviderCode != "ETIMEDOUT" || attempt.Message == "" || containsPII(attempt.Message) {
		t.Errorf("текст попытки не очищен: %q", attempt.Message)
	}

	cases := []struct {
		name string
		new  func() (Attempt, error)
	}{
		{"номер", func() (Attempt, error) { return NewAttempt(0, AttemptClassBusiness, "", "", "", at) }},
		{"класс", func() (Attempt, error) { return NewAttempt(1, "", "", "", "", at) }},
		{"код", func() (Attempt, error) { return NewAttempt(1, AttemptClassBusiness, "BAD", "", "", at) }},
		{"момент", func() (Attempt, error) { return NewAttempt(1, AttemptClassBusiness, "", "", "", time.Time{}) }},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if _, err := testCase.new(); !errors.Is(err, ErrInvalidValue) {
				t.Errorf("ожидалась ошибка значения, получено: %v", err)
			}
		})
	}

	if attempt, err := NewAttempt(2, AttemptClassBusiness, "", "", "", at); err != nil || attempt.Code != "" {
		t.Errorf("попытка без кода должна создаваться: %v", err)
	}
}

func containsPII(text string) bool {
	return contains(text, "@") || contains(text, "999") || contains(text, "secret")
}

func contains(text, fragment string) bool {
	for i := 0; i+len(fragment) <= len(text); i++ {
		if text[i:i+len(fragment)] == fragment {
			return true
		}
	}
	return false
}
