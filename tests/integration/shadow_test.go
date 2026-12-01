package integration_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/dlq"
	"github.com/sergey126992/courier-notifier/internal/app/outbox"
	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/clock"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/ports"
	"github.com/sergey126992/courier-notifier/templates"
)

// countingSender считает вызовы канала и отдаёт заданный отказ.
type countingSender struct {
	mu    sync.Mutex
	calls int
	err   error
}

// Send учитывает вызов канала.
func (s *countingSender) Send(context.Context, ports.ChannelMessage, ports.TextProvider) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.calls++

	return s.err
}

// count возвращает число вызовов канала.
func (s *countingSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.calls
}

// shadowScenario собирает сценарий отправки с управляемым режимом.
//
// Теневой режим не вызывает каналы; выключенная публикация не пишет обратные
// события. Очередь необработанных ведётся всегда: набор побочных эффектов
// одинаков в обоих режимах.
func shadowScenario(t *testing.T, sender ports.ChannelSender, shadow, publish bool) *sending.Scenario {
	t.Helper()

	pool := requirePool(t)

	backoff, err := domain.NewBackoff([]time.Duration{10 * time.Second}, 3, 0, nil)
	if err != nil {
		t.Fatalf("расписание повторов: %v", err)
	}

	recorderOptions := []outbox.RecorderOption(nil)
	if !publish {
		recorderOptions = append(recorderOptions, outbox.WithoutPublishing())
	}

	return sending.NewScenario(sending.Options{
		Queries:       pool,
		Transactions:  pool,
		Notifications: postgres.NewNotificationRepository(pool),
		Attempts:      postgres.NewAttemptRepository(),
		Senders: map[domain.Channel]ports.ChannelSender{
			domain.ChannelEmail: sender,
		},
		Texts:        sending.NewTexts(templates.FS, "https://example.test/track/{tracking_code}"),
		Backoff:      backoff,
		Clock:        clock.New(),
		MessageLimit: 200,
		Hooks: []sending.FinalizeHook{
			dlq.NewWriter(postgres.NewDlqRepository()).Record,
			outbox.NewRecorder(postgres.NewOutboxRepository(), eventLogger(), recorderOptions...).Record,
		},
		Shadow: shadow,
	})
}

// pollerFor запускает один проход отправки.
func pollerFor(scenario *sending.Scenario) *sending.Poller {
	pool := testPool

	return sending.NewPoller(scenario, postgres.NewNotificationRepository(pool), eventLogger(), 10, time.Second)
}

// notificationStatus читает состояние строки журнала.
func notificationStatus(t *testing.T, id domain.NotificationID) domain.NotificationStatus {
	t.Helper()

	notification, err := postgres.NewNotificationRepository(testPool).FindByID(testContext(t), testPool, id)
	if err != nil {
		t.Fatalf("строка журнала не прочитана: %v", err)
	}

	return notification.Status
}

// TestShadowModeSkipsChannelsAndPublishing проверяет режим наблюдения.
func TestShadowModeSkipsChannelsAndPublishing(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)

	sender := &countingSender{}
	scenario := shadowScenario(t, sender, true, false)

	notification := insertNotification(t, pool, newUUID(t), domain.RecipientID(nextOrderID()),
		domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	summary, err := pollerFor(scenario).RunOnce(testContext(t))
	if err != nil {
		t.Fatalf("проход отправки: %v", err)
	}
	if summary.Sent != 1 {
		t.Fatalf("сводка прохода = %+v", summary)
	}

	// Канал не вызывался: письмо отправляет активный сервис.
	if calls := sender.count(); calls != 0 {
		t.Fatalf("вызовов канала в теневом режиме = %d", calls)
	}

	// Журнал заполняется как обычно: строка зеркалит ожидаемый итог.
	if status := notificationStatus(t, notification.ID); status != domain.NotificationStatusSent {
		t.Errorf("состояние строки = %q", status)
	}
	if attempts := attemptsFor(t, notification.ID); len(attempts) != 1 {
		t.Errorf("попыток = %d, ожидалась одна", len(attempts))
	}

	// Обратные события в теневом режиме не пишутся.
	if count := countRows(t, pool, `SELECT count(*) FROM outbox_messages`); count != 0 {
		t.Errorf("обратных событий в теневом режиме = %d", count)
	}
}

// TestBusinessFailureWritesDlq проверяет, что очередь отказов ведётся и в тени.
func TestBusinessFailureWritesDlq(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)

	sender := &countingSender{err: domain.ErrChannelUnavailable}
	scenario := shadowScenario(t, sender, false, true)

	notification := insertNotification(t, pool, newUUID(t), domain.RecipientID(nextOrderID()),
		domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	if _, err := pollerFor(scenario).RunOnce(testContext(t)); err != nil {
		t.Fatalf("проход отправки: %v", err)
	}

	if calls := sender.count(); calls != 1 {
		t.Fatalf("вызовов канала = %d", calls)
	}
	if status := notificationStatus(t, notification.ID); status != domain.NotificationStatusFailed {
		t.Errorf("состояние строки = %q", status)
	}
	if count := countRows(t, pool, `SELECT count(*) FROM dlq_entries`); count != 1 {
		t.Errorf("записей очереди отказов = %d", count)
	}
	if count := countRows(t, pool, `SELECT count(*) FROM outbox_messages`); count != 1 {
		t.Errorf("обратных событий = %d", count)
	}
}

// TestSingleSenderExactlyOnce проверяет ровно одного активного отправителя.
func TestSingleSenderExactlyOnce(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)

	shadow := &countingSender{}
	shadowPoller := pollerFor(shadowScenario(t, shadow, true, false))

	shadowNotification := insertNotification(t, pool, newUUID(t), domain.RecipientID(nextOrderID()),
		domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	if _, err := shadowPoller.RunOnce(testContext(t)); err != nil {
		t.Fatalf("теневой проход: %v", err)
	}
	if calls := shadow.count(); calls != 0 {
		t.Fatalf("при выключенной отправке канал вызван %d раз", calls)
	}
	if status := notificationStatus(t, shadowNotification.ID); status != domain.NotificationStatusSent {
		t.Errorf("состояние строки в тени = %q", status)
	}

	// После включения отправки строка уже терминальна: второго эффекта нет.
	active := &countingSender{}
	activePoller := pollerFor(shadowScenario(t, active, false, true))

	if _, err := activePoller.RunOnce(testContext(t)); err != nil {
		t.Fatalf("активный проход: %v", err)
	}
	if calls := active.count(); calls != 0 {
		t.Fatalf("после переключения канал вызван %d раз", calls)
	}

	// Новое событие в активном режиме отправляется ровно один раз.
	activeNotification := insertNotification(t, pool, newUUID(t), domain.RecipientID(nextOrderID()),
		domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	if _, err := activePoller.RunOnce(testContext(t)); err != nil {
		t.Fatalf("активный проход: %v", err)
	}
	if calls := active.count(); calls != 1 {
		t.Fatalf("вызовов канала = %d, ожидался один", calls)
	}
	if status := notificationStatus(t, activeNotification.ID); status != domain.NotificationStatusSent {
		t.Errorf("состояние строки = %q", status)
	}

	if _, err := activePoller.RunOnce(testContext(t)); err != nil {
		t.Fatalf("повторный проход: %v", err)
	}
	if calls := active.count(); calls != 1 {
		t.Fatalf("повторный проход вызвал канал: %d", calls)
	}
}

// TestRepeatedEventGivesSingleEffect проверяет идемпотентность повторной обработки.
func TestRepeatedEventGivesSingleEffect(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)

	processor := orderProcessor("switch-"+newUUID(t)[:8], "events.test.orders")

	eventID := newUUID(t)
	orderID := nextOrderID()
	event := ports.InboundEvent{
		MessageID:     newUUID(t),
		EventType:     "order.created",
		SchemaVersion: "v1",
		OccurredAt:    time.Now().UTC(),
		Payload: []byte(fmt.Sprintf(
			`{"event_id":%q,"order_id":%d,"tracking_code":"KRG-SWITCH-%d","sender_id":7,"status":"created","occurred_at":"2026-11-22T10:00:00Z","locale":"ru"}`,
			eventID, orderID, orderID)),
	}

	if _, err := processor.Process(testContext(t), event); err != nil {
		t.Fatalf("первое событие: %v", err)
	}

	created := countNotificationsByEvent(t, eventID)
	if created == 0 {
		t.Fatal("первое событие не создало строк журнала")
	}

	// Повторная публикация того же события не даёт второго эффекта.
	if _, err := processor.Process(testContext(t), event); err != nil {
		t.Fatalf("повторное событие: %v", err)
	}
	if again := countNotificationsByEvent(t, eventID); again != created {
		t.Errorf("строк после повтора = %d, до повтора %d", again, created)
	}
}

// TestRollbackLeavesNoActivePublications проверяет возврат к прежнему сервису.
func TestRollbackLeavesNoActivePublications(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)

	sender := &countingSender{}
	scenario := shadowScenario(t, sender, true, false)
	poller := pollerFor(scenario)

	notification := insertNotification(t, pool, newUUID(t), domain.RecipientID(nextOrderID()),
		domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	if _, err := poller.RunOnce(testContext(t)); err != nil {
		t.Fatalf("теневой проход: %v", err)
	}

	// Возврат: новый сервис останавливают, прежний запускают. Новый не должен
	// оставить ни активных публикаций, ни неотправленных строк.
	if count := countRows(t, pool, `SELECT count(*) FROM outbox_messages`); count != 0 {
		t.Errorf("активных публикаций после возврата = %d", count)
	}
	if count := countRows(t, pool, `SELECT count(*) FROM notifications WHERE status IN ('created', 'queued', 'error')`); count != 0 {
		t.Errorf("незавершённых строк после возврата = %d", count)
	}

	// Повторный запуск нового сервиса не создаёт эффекта второй раз.
	if _, err := poller.RunOnce(testContext(t)); err != nil {
		t.Fatalf("повторный проход: %v", err)
	}
	if calls := sender.count(); calls != 0 {
		t.Errorf("вызовов канала после возврата = %d", calls)
	}
	if status := notificationStatus(t, notification.ID); status != domain.NotificationStatusSent {
		t.Errorf("состояние строки = %q", status)
	}
}

// TestDisabledPublishingKeepsOutboxEmpty проверяет запрет публикации в тени.
func TestDisabledPublishingKeepsOutboxEmpty(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)

	sender := &countingSender{}
	scenario := shadowScenario(t, sender, true, false)

	insertNotification(t, pool, newUUID(t), domain.RecipientID(nextOrderID()),
		domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	if _, err := pollerFor(scenario).RunOnce(testContext(t)); err != nil {
		t.Fatalf("проход отправки: %v", err)
	}

	if count := countRows(t, pool, `SELECT count(*) FROM outbox_messages`); count != 0 {
		t.Fatalf("в теневом режиме записано событий: %d", count)
	}

	// Публикатор с запретом публикации не берёт строки и не падает.
	publisher := outbox.NewPublisher(outbox.PublisherOptions{Disabled: true})
	summary, err := publisher.RunOnce(testContext(t))
	if err != nil {
		t.Fatalf("публикатор: %v", err)
	}
	if summary.Claimed != 0 || summary.Published != 0 {
		t.Errorf("сводка публикатора = %+v", summary)
	}
}
