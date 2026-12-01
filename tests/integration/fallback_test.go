package integration_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/clock"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/infra/push"
	"github.com/sergey126992/courier-notifier/internal/ports"
	"github.com/sergey126992/courier-notifier/templates"
)

// stubSender — отправитель канала с заданной ошибкой.
type stubSender struct{ err error }

// Send возвращает заданную ошибку канала.
func (s stubSender) Send(context.Context, ports.ChannelMessage, ports.TextProvider) error {
	return s.err
}

// newFallbackScenario собирает сценарий отправки с замещением канала.
func newFallbackScenario(t *testing.T, depth int, codes []domain.ErrorCode, senders map[domain.Channel]ports.ChannelSender) *sending.Scenario {
	t.Helper()

	pool := requirePool(t)

	backoff, err := domain.NewBackoff([]time.Duration{10 * time.Second}, 3, 0, nil)
	if err != nil {
		t.Fatalf("расписание повторов: %v", err)
	}

	return sending.NewScenario(sending.Options{
		Queries:       pool,
		Transactions:  pool,
		Notifications: postgres.NewNotificationRepository(pool),
		Attempts:      postgres.NewAttemptRepository(),
		Senders:       senders,
		Texts:         sending.NewTexts(templates.FS, "https://example.test/track/{tracking_code}"),
		Backoff:       backoff,
		Clock:         clock.New(),
		MessageLimit:  200,
		Hooks:         finalizeHooks(),
		Fallback: sending.FallbackOptions{
			DepthLimit: depth,
			Codes:      codes,
			Planner:    newPreferenceResolver(t),
			Dedup:      postgres.NewDedupRepository(),
		},
	})
}

// pushSenders собирает канал push с детерминированным отказом провайдера.
func pushSenders(t *testing.T, rejected int64) map[domain.Channel]ports.ChannelSender {
	t.Helper()

	clockSource := clock.New()

	return map[domain.Channel]ports.ChannelSender{
		domain.ChannelPush: push.NewChannel(push.ChannelOptions{
			Tokens:  postgres.NewDeviceTokenRepository(),
			Queries: requirePool(t),
			Provider: push.NewFakeProvider(push.FakeOptions{
				Transactions:   requirePool(t),
				Messages:       postgres.NewPushRepository(),
				Clock:          clockSource,
				FailRecipients: []int64{rejected},
			}),
			Clock: clockSource,
		}),
	}
}

func TestFallbackCreatesNextChannelOnce(t *testing.T) {
	requirePool(t)

	recipient := nextOrderID()
	insertContact(t, postgres.NewContactRepository(), recipient, "fallback@example.test")
	insertDeviceToken(t, recipient)

	notification := insertNotification(t, requirePool(t), newUUID(t), domain.RecipientID(recipient),
		domain.ChannelPush, domain.EventTypeOrderCancelled, domain.TemplateOrderCancelledPush)

	scenario := newFallbackScenario(t, 3, []domain.ErrorCode{domain.ErrorCodePushProviderRejected}, pushSenders(t, recipient))

	status, err := scenario.Send(testContext(t), notification.ID)
	if err != nil {
		t.Fatalf("отправка: %v", err)
	}
	if status != domain.NotificationStatusFailed {
		t.Fatalf("статус строки = %s, ожидался failed", status)
	}

	journal := journalRows(t, string(notification.EventID))
	if len(journal) != 2 {
		t.Fatalf("строк журнала %d, ожидалось 2: %+v", len(journal), journal)
	}
	if journal[0].channel != "push" || journal[0].status != "failed" || journal[0].lastError != domain.ErrorCodePushProviderRejected.String() {
		t.Fatalf("строка отказа = %+v", journal[0])
	}
	if journal[1].channel != "email" || journal[1].status != "created" {
		t.Fatalf("строка следующего канала = %+v", journal[1])
	}
	if journal[1].fallbackFrom == nil || *journal[1].fallbackFrom != notification.ID.Int64() {
		t.Fatalf("ссылка на предыдущую строку = %v", journal[1].fallbackFrom)
	}

	statuses := outboxStatuses(t, string(notification.EventID))
	if len(statuses) != 1 || statuses[0] != "notification.failed" {
		t.Fatalf("обратные события = %v", statuses)
	}

	// Повторная попытка по той же строке второго эффекта не даёт.
	if _, err := scenario.Send(testContext(t), notification.ID); err != nil {
		t.Fatalf("повторная отправка: %v", err)
	}
	if got := len(journalRows(t, string(notification.EventID))); got != 2 {
		t.Fatalf("после повтора строк %d, ожидалось 2", got)
	}
}

func TestFallbackStopsAtDepthLimit(t *testing.T) {
	requirePool(t)

	recipient := nextOrderID()
	insertContact(t, postgres.NewContactRepository(), recipient, "depth@example.test")
	insertDeviceToken(t, recipient)

	pool := requirePool(t)
	eventID := newUUID(t)

	parent := insertNotification(t, pool, eventID, domain.RecipientID(recipient),
		domain.ChannelEmail, domain.EventTypeOrderCancelled, domain.TemplateOrderCancelledEmail)

	// Строка уже на глубине 1: предел 2 не даёт создать третью строку цепочки.
	child := testNotification(t, eventID, domain.RecipientID(recipient),
		domain.ChannelPush, domain.EventTypeOrderCancelled, domain.TemplateOrderCancelledPush)
	child.FallbackFrom = &parent.ID
	saved, err := postgres.NewNotificationRepository(nil).Insert(testContext(t), pool, child)
	if err != nil {
		t.Fatalf("вставка строки цепочки: %v", err)
	}

	scenario := newFallbackScenario(t, 2, []domain.ErrorCode{domain.ErrorCodePushProviderRejected}, pushSenders(t, recipient))

	status, err := scenario.Send(testContext(t), saved.ID)
	if err != nil {
		t.Fatalf("отправка: %v", err)
	}
	if status != domain.NotificationStatusFailed {
		t.Fatalf("статус строки = %s, ожидался failed", status)
	}

	journal := journalRows(t, eventID)
	if len(journal) != 2 {
		t.Fatalf("предел глубины не соблюдён, строк %d: %+v", len(journal), journal)
	}
}

func TestFallbackSkipsInfrastructureFailure(t *testing.T) {
	requirePool(t)

	recipient := nextOrderID()
	insertContact(t, postgres.NewContactRepository(), recipient, "infra@example.test")
	insertDeviceToken(t, recipient)

	notification := insertNotification(t, requirePool(t), newUUID(t), domain.RecipientID(recipient),
		domain.ChannelPush, domain.EventTypeOrderCancelled, domain.TemplateOrderCancelledPush)

	senders := map[domain.Channel]ports.ChannelSender{
		domain.ChannelPush: stubSender{err: domain.WrapError(domain.ErrSendFailed, errors.New("сбой сети"))},
	}
	scenario := newFallbackScenario(t, 3, []domain.ErrorCode{domain.ErrorCodePushProviderRejected}, senders)

	status, err := scenario.Send(testContext(t), notification.ID)
	if err != nil {
		t.Fatalf("отправка: %v", err)
	}
	if status != domain.NotificationStatusError {
		t.Fatalf("статус строки = %s, ожидался error", status)
	}

	journal := journalRows(t, string(notification.EventID))
	if len(journal) != 1 {
		t.Fatalf("инфраструктурный сбой не должен замещаться: %+v", journal)
	}

	var nextAttempt *time.Time
	if err := requirePool(t).QueryRow(testContext(t),
		`SELECT next_attempt_at FROM notifications WHERE id = $1`, notification.ID.Int64()).Scan(&nextAttempt); err != nil {
		t.Fatalf("чтение момента повтора: %v", err)
	}
	if nextAttempt == nil {
		t.Fatal("инфраструктурный сбой должен назначать момент повтора")
	}

	if statuses := outboxStatuses(t, string(notification.EventID)); len(statuses) != 0 {
		t.Fatalf("обратное событие до терминального отказа: %v", statuses)
	}
}
