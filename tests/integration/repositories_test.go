package integration_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

func truncateAll(t *testing.T, pool *postgres.Pool) {
	t.Helper()
	_, err := pool.Exec(testContext(t), `TRUNCATE notifications, notification_attempts,
		notification_dedup, inbox_messages, outbox_messages, recipient_contacts,
		channel_bindings, push_messages, dlq_entries, notification_preferences,
		device_tokens, telegram_link_tokens RESTART IDENTITY CASCADE`)
	if err != nil {
		t.Fatalf("очистка тестовых таблиц: %v", err)
	}
}

func TestNotificationRepository(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	ctx := testContext(t)

	repository := postgres.NewNotificationRepository(pool)
	eventID := newUUID(t)
	saved := insertNotification(t, pool, eventID, domain.RecipientID(10), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	if !saved.ID.Valid() || saved.CreatedAt.IsZero() || saved.EventID != domain.EventID(eventID) {
		t.Fatalf("вставленная строка заполнена неверно: %+v", saved)
	}

	found, err := repository.FindByID(ctx, pool, saved.ID)
	if err != nil || found.ID != saved.ID {
		t.Fatalf("чтение по идентификатору: %v", err)
	}

	if _, opErr := repository.Insert(ctx, pool, testNotification(t, eventID, domain.RecipientID(10), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)); !errors.Is(opErr, ports.ErrAlreadyExists) {
		t.Fatalf("дубль уведомления должен отклоняться: %v", opErr)
	}

	queued := mustTake(t, saved)
	updated, err := repository.Save(ctx, pool, queued, domain.NotificationStatusCreated)
	if err != nil || updated.Status != domain.NotificationStatusQueued || updated.Attempts != 1 {
		t.Fatalf("смена состояния: %+v, %v", updated, err)
	}
	if _, opErr := repository.Save(ctx, pool, queued, domain.NotificationStatusCreated); !errors.Is(opErr, ports.ErrStateConflict) {
		t.Fatalf("повторная смена по старому состоянию должна отклоняться: %v", opErr)
	}

	sent, err := queued.MarkSent(time.Now().UTC())
	if err != nil {
		t.Fatalf("MarkSent: %v", err)
	}
	updated, err = repository.Save(ctx, pool, sent, domain.NotificationStatusQueued)
	if err != nil || updated.Status != domain.NotificationStatusSent || updated.SentAt == nil {
		t.Fatalf("сохранение sent: %+v, %v", updated, err)
	}

	if _, opErr := repository.FindByID(ctx, pool, domain.NotificationID(999999)); !errors.Is(opErr, ports.ErrNotFound) {
		t.Fatalf("отсутствующая строка должна давать ErrNotFound: %v", opErr)
	}

	attemptRepository := postgres.NewAttemptRepository()
	record, err := attemptRepository.Insert(ctx, pool, ports.AttemptRecord{
		NotificationID: saved.ID,
		Attempt: domain.Attempt{
			Number: 1, Class: domain.AttemptClassBusiness, Code: domain.ErrorCodeProviderRejected,
			Message: "user@example.com", ProviderCode: "REJECTED", At: time.Now().UTC(),
		},
		Status: ports.AttemptStatusFailed,
	})
	if err != nil || record.ID == 0 {
		t.Fatalf("вставка попытки: %+v, %v", record, err)
	}
	if record.Attempt.Message != "user@example.com" {
		t.Logf("текст попытки: %q", record.Attempt.Message)
	}
	if _, opErr := attemptRepository.Insert(ctx, pool, ports.AttemptRecord{
		NotificationID: saved.ID,
		Attempt:        domain.Attempt{Number: 1, Class: domain.AttemptClassBusiness, At: time.Now().UTC()},
		Status:         ports.AttemptStatusFailed,
	}); !errors.Is(opErr, ports.ErrAlreadyExists) {
		t.Fatalf("дубль попытки должен отклоняться: %v", opErr)
	}
	list, err := attemptRepository.ListByNotification(ctx, pool, saved.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("список попыток: %d, %v", len(list), err)
	}
}

func TestDedupAndInboxRepositories(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	ctx := testContext(t)

	dedup := postgres.NewDedupRepository()
	eventID := domain.EventID(newUUID(t))
	claimed, err := dedup.Claim(ctx, pool, eventID, domain.RecipientID(10), domain.ChannelEmail, nil)
	if err != nil || !claimed {
		t.Fatalf("первый захват ключа: %v, %v", claimed, err)
	}
	claimed, err = dedup.Claim(ctx, pool, eventID, domain.RecipientID(10), domain.ChannelEmail, nil)
	if err != nil || claimed {
		t.Fatalf("повторный захват ключа должен давать false: %v, %v", claimed, err)
	}

	inbox := postgres.NewInboxRepository()
	messageID := newUUID(t)
	registered, err := inbox.Register(ctx, pool, messageID, "notifier", "events.orders", time.Now().UTC())
	if err != nil || !registered {
		t.Fatalf("первая регистрация сообщения: %v, %v", registered, err)
	}
	registered, err = inbox.Register(ctx, pool, messageID, "notifier", "events.orders", time.Now().UTC())
	if err != nil || registered {
		t.Fatalf("повторная регистрация должна давать false: %v, %v", registered, err)
	}
	if err := inbox.Mark(ctx, pool, messageID, "notifier", domain.InboxStatusProcessed, "", time.Now().UTC()); err != nil {
		t.Fatalf("отметка обработанного сообщения: %v", err)
	}
	if err := inbox.Mark(ctx, pool, newUUID(t), "notifier", domain.InboxStatusProcessed, "", time.Now().UTC()); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("отметка отсутствующего сообщения: %v", err)
	}
}

func TestContactAndBindingRepositories(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	ctx := testContext(t)

	contacts := postgres.NewContactRepository()
	firstEvent := newUUID(t)
	secondEvent := newUUID(t)
	_, err := contacts.Upsert(ctx, pool, ports.ContactRecord{UserID: 10, Email: "first@example.com", Locale: "ru", SourceEventID: &firstEvent})
	if err != nil {
		t.Fatalf("первый upsert контакта: %v", err)
	}
	second, err := contacts.Upsert(ctx, pool, ports.ContactRecord{UserID: 10, Email: "second@example.com", Locale: "ru", SourceEventID: &secondEvent})
	if err != nil {
		t.Fatalf("второй upsert контакта: %v", err)
	}
	if count := countRows(t, pool, `SELECT count(*) FROM recipient_contacts WHERE user_id = 10`); count != 1 {
		t.Fatalf("строк контакта = %d", count)
	}
	if second.Email != "second@example.com" || second.SourceEventID == nil || *second.SourceEventID != secondEvent {
		t.Fatalf("контакт не обновился: %+v", second)
	}

	bindings := postgres.NewChannelBindingRepository()
	binding, err := bindings.Insert(ctx, pool, ports.ChannelBindingRecord{UserID: 10, Channel: domain.ChannelPush, Address: "device-token"})
	if err != nil || binding.ID == 0 {
		t.Fatalf("вставка привязки: %+v, %v", binding, err)
	}
	if _, err := bindings.Insert(ctx, pool, ports.ChannelBindingRecord{UserID: 10, Channel: domain.ChannelPush, Address: "other-token"}); !errors.Is(err, ports.ErrAlreadyExists) {
		t.Fatalf("вторая активная привязка должна отклоняться: %v", err)
	}
	if err := bindings.Revoke(ctx, pool, binding.ID, time.Now().UTC()); err != nil {
		t.Fatalf("отзыв привязки: %v", err)
	}
	if _, err := bindings.FindActive(ctx, pool, 10, domain.ChannelPush); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("отозванная привязка не должна находиться: %v", err)
	}
	if _, err := bindings.Insert(ctx, pool, ports.ChannelBindingRecord{UserID: 10, Channel: domain.ChannelPush, Address: "new-token"}); err != nil {
		t.Fatalf("после отзыва новая привязка разрешена: %v", err)
	}
}

func TestOutboxRepository(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	ctx := testContext(t)

	outbox := postgres.NewOutboxRepository()
	record, err := outbox.Insert(ctx, pool, ports.OutboxRecord{
		EventType: "notification.sent", SchemaVersion: "v1",
		AggregateType: "notification", AggregateID: 1,
		Payload: []byte(`{"status":"sent"}`),
	})
	if err != nil || record.MessageID == "" {
		t.Fatalf("вставка обратного события: %+v, %v", record, err)
	}
	if _, opErr := outbox.Insert(ctx, pool, ports.OutboxRecord{
		MessageID: record.MessageID, EventType: "notification.sent", SchemaVersion: "v1",
		AggregateType: "notification", AggregateID: 1, Payload: []byte(`{}`),
	}); !errors.Is(opErr, ports.ErrAlreadyExists) {
		t.Fatalf("дубль обратного события должен отклоняться: %v", opErr)
	}

	attempts, err := outbox.MarkFailed(ctx, pool, record.MessageID, "broker unavailable", time.Now().UTC().Add(time.Minute))
	if err != nil || attempts != 1 {
		t.Fatalf("ошибка публикации: %d, %v", attempts, err)
	}
	if opErr := outbox.MarkPublished(ctx, pool, record.MessageID, time.Now().UTC()); opErr != nil {
		t.Fatalf("отметка публикации: %v", opErr)
	}
	if opErr := outbox.MarkPublished(ctx, pool, record.MessageID, time.Now().UTC()); !errors.Is(opErr, ports.ErrStateConflict) {
		t.Fatalf("повторная публикация должна отклоняться: %v", opErr)
	}

	pending, err := outbox.Insert(ctx, pool, ports.OutboxRecord{
		EventType: "notification.sent", SchemaVersion: "v1",
		AggregateType: "notification", AggregateID: 2,
		Payload: []byte(`{}`), AvailableAt: time.Now().UTC().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("вставка будущего события: %v", err)
	}

	err = app.WithinTransaction(ctx, pool, func(ctx context.Context, tx ports.Tx) error {
		list, listErr := outbox.ListPending(ctx, tx, 10)
		if listErr != nil {
			return listErr
		}
		for _, item := range list {
			if item.MessageID == pending.MessageID {
				t.Fatalf("событие с будущим available_at не должно выбираться")
			}
		}
		return errors.New("проверка отката")
	})
	if err == nil {
		t.Fatal("ожидалась ошибка транзакции")
	}
}

func TestClaimReadyDoesNotOverlap(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)

	first := insertNotification(t, pool, newUUID(t), domain.RecipientID(10), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)
	second := insertNotification(t, pool, newUUID(t), domain.RecipientID(11), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)
	third := insertNotification(t, pool, newUUID(t), domain.RecipientID(12), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	future := time.Now().UTC().Add(time.Hour)
	delayed := testNotification(t, newUUID(t), domain.RecipientID(13), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)
	delayed.NextAttemptAt = &future
	repository := postgres.NewNotificationRepository(pool)
	delayedSaved, err := repository.Insert(testContext(t), pool, delayed)
	if err != nil {
		t.Fatalf("вставка отложенного уведомления: %v", err)
	}

	var (
		waitGroup sync.WaitGroup
		mu        sync.Mutex
		claimed   []domain.NotificationID
		failures  []error
	)
	waitGroup.Add(2)
	for range 2 {
		go func() {
			defer waitGroup.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			batch, err := repository.ClaimReady(ctx, 2)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failures = append(failures, err)
				return
			}
			for _, item := range batch {
				claimed = append(claimed, item.ID)
			}
		}()
	}
	waitGroup.Wait()
	if len(failures) > 0 {
		t.Fatalf("захват пачек: %v", failures)
	}

	seen := make(map[domain.NotificationID]bool, len(claimed))
	for _, id := range claimed {
		if seen[id] {
			t.Fatalf("строка %d взята двумя пачками", id)
		}
		seen[id] = true
	}
	for _, expected := range []domain.NotificationID{first.ID, second.ID, third.ID} {
		if !seen[expected] {
			t.Errorf("готовая строка %d не попала в работу", expected)
		}
	}
	if seen[delayedSaved.ID] {
		t.Fatalf("строка с будущим next_attempt_at попала в работу")
	}

	for _, id := range []domain.NotificationID{first.ID, second.ID, third.ID} {
		item, err := repository.FindByID(testContext(t), pool, id)
		if err != nil {
			t.Fatalf("чтение взятой строки: %v", err)
		}
		if item.Status != domain.NotificationStatusQueued || item.Attempts != 1 {
			t.Errorf("взятая строка %d: %+v", id, item)
		}
	}
}

func TestTransactionRollback(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	ctx := testContext(t)

	repository := postgres.NewNotificationRepository(pool)
	eventID := newUUID(t)
	err := app.WithinTransaction(ctx, pool, func(ctx context.Context, tx ports.Tx) error {
		if _, err := repository.Insert(ctx, tx, testNotification(t, eventID, domain.RecipientID(10), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)); err != nil {
			return err
		}
		return errors.New("искусственная ошибка второго шага")
	})
	if err == nil {
		t.Fatal("ожидалась ошибка транзакции")
	}
	if count := countRows(t, pool, `SELECT count(*) FROM notifications WHERE event_id = $1::uuid`, eventID); count != 0 {
		t.Fatalf("после отката осталось строк: %d", count)
	}

	if err := app.WithinTransaction(ctx, pool, func(ctx context.Context, tx ports.Tx) error {
		_, err := repository.Insert(ctx, tx, testNotification(t, eventID, domain.RecipientID(10), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail))
		return err
	}); err != nil {
		t.Fatalf("успешная транзакция: %v", err)
	}
	if count := countRows(t, pool, `SELECT count(*) FROM notifications WHERE event_id = $1::uuid`, eventID); count != 1 {
		t.Fatalf("после фиксации строк: %d", count)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := app.WithinTransaction(cancelled, pool, func(ctx context.Context, tx ports.Tx) error {
		_, err := repository.Insert(ctx, tx, testNotification(t, newUUID(t), domain.RecipientID(11), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail))
		return err
	}); err == nil {
		t.Fatal("отменённый контекст должен отменять транзакцию")
	}
}

func TestJournalKeysetPagination(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	ctx := testContext(t)

	repository := postgres.NewNotificationRepository(pool)
	base := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)
	ids := make([]domain.NotificationID, 0, 3)
	for index := 0; index < 3; index++ {
		saved := insertNotification(t, pool, newUUID(t), domain.RecipientID(20+index), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)
		if _, err := pool.Exec(ctx, `UPDATE notifications SET created_at = $2 WHERE id = $1`, saved.ID.Int64(), base.Add(time.Duration(index)*time.Minute)); err != nil {
			t.Fatalf("сдвиг created_at: %v", err)
		}
		ids = append(ids, saved.ID)
	}

	firstPage, err := repository.List(ctx, pool, ports.NotificationFilter{Limit: 2})
	if err != nil || len(firstPage) != 2 {
		t.Fatalf("первая страница: %d, %v", len(firstPage), err)
	}
	if firstPage[0].ID != ids[0] || firstPage[1].ID != ids[1] {
		t.Fatalf("порядок первой страницы неверен: %+v", firstPage)
	}

	saved := insertNotification(t, pool, newUUID(t), domain.RecipientID(30), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)
	if _, opErr := pool.Exec(ctx, `UPDATE notifications SET created_at = $2 WHERE id = $1`, saved.ID.Int64(), base.Add(10*time.Minute)); opErr != nil {
		t.Fatalf("сдвиг created_at новой строки: %v", opErr)
	}

	cursorTime := firstPage[1].CreatedAt
	cursorID := firstPage[1].ID
	secondPage, err := repository.List(ctx, pool, ports.NotificationFilter{
		AfterCreatedAt: &cursorTime,
		AfterID:        &cursorID,
		Limit:          10,
	})
	if err != nil || len(secondPage) != 2 {
		t.Fatalf("вторая страница: %d, %v", len(secondPage), err)
	}
	if secondPage[0].ID != ids[2] || secondPage[1].ID != saved.ID {
		t.Fatalf("вторая страница = %+v", secondPage)
	}
	if _, err := repository.List(ctx, pool, ports.NotificationFilter{AfterCreatedAt: &cursorTime}); !errors.Is(err, ports.ErrInvalidArgument) {
		t.Fatalf("неполный курсор должен отклоняться: %v", err)
	}
}

func mustTake(t *testing.T, notification domain.Notification) domain.Notification {
	t.Helper()
	taken, err := notification.Take()
	if err != nil {
		t.Fatalf("Take: %v", err)
	}
	return taken
}
