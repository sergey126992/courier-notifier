package integration_test

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"github.com/sergey126992/courier-notifier/internal/app/dlq"
	"github.com/sergey126992/courier-notifier/internal/app/maintenance"
	"github.com/sergey126992/courier-notifier/internal/app/outbox"
	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/amqp"
	"github.com/sergey126992/courier-notifier/internal/infra/clock"
	"github.com/sergey126992/courier-notifier/internal/infra/contracts"
	"github.com/sergey126992/courier-notifier/internal/infra/mail"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/infra/push"
	"github.com/sergey126992/courier-notifier/internal/ports"
	"github.com/sergey126992/courier-notifier/templates"
)

// finalizeFixture — сценарий отправки с побочными эффектами.
type finalizeFixture struct {
	scenario      *sending.Scenario
	notifications *postgres.NotificationRepository
	entries       *postgres.DlqRepository
	events        *postgres.OutboxRepository
	contacts      *postgres.ContactRepository
}

// newFinalizeFixture собирает сценарий с записью DLQ и Outbox.
func newFinalizeFixture(t *testing.T, hooks ...sending.FinalizeHook) *finalizeFixture {
	t.Helper()

	requirePool(t)

	backoff, err := domain.NewBackoff([]time.Duration{10 * time.Second}, 3, 0, nil)
	if err != nil {
		t.Fatalf("расписание повторов: %v", err)
	}

	clockSource := clock.New()
	notifications := postgres.NewNotificationRepository(testPool)
	entries := postgres.NewDlqRepository()
	events := postgres.NewOutboxRepository()
	contacts := postgres.NewContactRepository()

	base := []sending.FinalizeHook{dlq.NewWriter(entries).Record, outbox.NewRecorder(events, nil).Record}
	hooks = append(base, hooks...)

	scenario := sending.NewScenario(sending.Options{
		Queries:       testPool,
		Transactions:  testPool,
		Notifications: notifications,
		Attempts:      postgres.NewAttemptRepository(),
		Senders: map[domain.Channel]ports.ChannelSender{
			domain.ChannelEmail: mail.NewSender(config.SMTPConfig{Host: "127.0.0.1", Port: 1, TLS: config.SMTPTLSNone, Timeout: 2 * time.Second, From: "notifier@kargo.local"}, contacts, testPool),
			domain.ChannelPush: push.NewChannel(push.ChannelOptions{
				Tokens:   postgres.NewDeviceTokenRepository(),
				Queries:  testPool,
				Provider: push.NewFakeProvider(push.FakeOptions{Transactions: testPool, Messages: postgres.NewPushRepository(), Clock: clockSource}),
				Clock:    clockSource,
			}),
		},
		Texts:        sending.NewTexts(templates.FS, "https://example.test/track/{tracking_code}"),
		Backoff:      backoff,
		Clock:        clockSource,
		MessageLimit: 200,
		Hooks:        hooks,
	})

	return &finalizeFixture{
		scenario:      scenario,
		notifications: notifications,
		entries:       entries,
		events:        events,
		contacts:      contacts,
	}
}

// dlqEntry читает запись очереди по паре «уведомление — канал».
func dlqEntry(t *testing.T, notificationID domain.NotificationID, channel domain.Channel) ports.DlqRecord {
	t.Helper()

	var id int64
	err := testPool.QueryRow(testContext(t),
		`SELECT id FROM dlq_entries WHERE notification_id = $1 AND channel = $2`,
		notificationID.Int64(), string(channel)).Scan(&id)
	if err != nil {
		t.Fatalf("запись DLQ не найдена: %v", err)
	}

	record, err := postgres.NewDlqRepository().FindByID(testContext(t), testPool, id)
	if err != nil {
		t.Fatalf("чтение записи DLQ: %v", err)
	}
	return record
}

// outboxRows читает обратные события уведомления.
func outboxRows(t *testing.T, notificationID domain.NotificationID) []ports.OutboxRecord {
	t.Helper()

	rows, err := testPool.Query(testContext(t),
		`SELECT id, message_id, event_type, schema_version, aggregate_type, aggregate_id,
		        payload, correlation_id, published_at, attempts, last_error, available_at, created_at
		 FROM outbox_messages WHERE aggregate_id = $1 ORDER BY id`, notificationID.Int64())
	if err != nil {
		t.Fatalf("чтение Outbox: %v", err)
	}
	defer rows.Close()

	records := make([]ports.OutboxRecord, 0)
	for rows.Next() {
		var (
			id            int64
			messageID     string
			eventType     string
			schemaVersion string
			aggregateType string
			aggregateID   int64
			payload       []byte
			correlationID *string
			publishedAt   *time.Time
			attempts      int16
			lastError     *string
			availableAt   time.Time
			createdAt     time.Time
		)
		if err := rows.Scan(&id, &messageID, &eventType, &schemaVersion, &aggregateType, &aggregateID,
			&payload, &correlationID, &publishedAt, &attempts, &lastError, &availableAt, &createdAt); err != nil {
			t.Fatalf("чтение строки Outbox: %v", err)
		}
		records = append(records, ports.OutboxRecord{
			ID: id, MessageID: messageID, EventType: eventType, SchemaVersion: schemaVersion,
			AggregateType: aggregateType, AggregateID: aggregateID, Payload: payload,
			CorrelationID: correlationID, PublishedAt: publishedAt, Attempts: int(attempts),
			LastError: lastError, AvailableAt: availableAt, CreatedAt: createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("чтение Outbox: %v", err)
	}
	return records
}

func TestFailedSendCreatesDLQAndOutbox(t *testing.T) {
	requirePool(t)
	fixture := newFinalizeFixture(t)

	eventID := newUUID(t)
	notification := insertNotification(t, testPool, eventID, domain.RecipientID(nextOrderID()), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	status, err := fixture.scenario.Send(testContext(t), notification.ID)
	if err != nil {
		t.Fatalf("отправка: %v", err)
	}
	if status != domain.NotificationStatusFailed {
		t.Fatalf("статус = %s, ожидался failed", status)
	}

	entry := dlqEntry(t, notification.ID, domain.ChannelEmail)
	if entry.State != domain.DlqStateOpen {
		t.Errorf("состояние записи DLQ = %s, ожидалось open", entry.State)
	}
	if entry.ErrorCode == nil || *entry.ErrorCode != domain.ErrorCodeRecipientUnknown.String() {
		t.Errorf("код причины DLQ = %v", entry.ErrorCode)
	}
	if entry.Attempts != 1 || entry.EventID != domain.EventID(eventID) {
		t.Errorf("снимок DLQ: попытка %d, событие %s", entry.Attempts, entry.EventID)
	}

	rows := outboxRows(t, notification.ID)
	if len(rows) != 1 || rows[0].EventType != outbox.EventFailed {
		t.Fatalf("события Outbox: %+v", rows)
	}
	if strings.Contains(string(rows[0].Payload), "@") {
		t.Error("в нагрузке обратного события похоже на адрес почты")
	}

	validator, err := contracts.NewValidator(contractsDirForTests(t))
	if err != nil {
		t.Fatalf("схемы событий: %v", err)
	}
	document := envelopeFor(rows[0])
	if err := validator.Validate(testContext(t), rows[0].EventType, rows[0].SchemaVersion, document); err != nil {
		t.Errorf("нагрузка обратного события не соответствует схеме: %v", err)
	}
}

func TestSentClosesDLQAndWritesSentEvent(t *testing.T) {
	requirePool(t)
	fixture := newFinalizeFixture(t)

	recipient := nextOrderID()
	insertDeviceToken(t, recipient)

	eventID := newUUID(t)
	notification := insertNotification(t, testPool, eventID, domain.RecipientID(recipient), domain.ChannelPush, domain.EventTypeOrderAssigned, domain.TemplateOrderAssignedPush)

	if _, err := fixture.entries.UpsertOpen(testContext(t), testPool, ports.DlqRecord{
		NotificationID: notification.ID,
		Channel:        domain.ChannelPush,
		State:          domain.DlqStateOpen,
		EventID:        notification.EventID,
		EventType:      notification.EventType,
		RecipientID:    notification.RecipientID,
		RecipientRole:  notification.Role,
		Attempts:       1,
		FailedAt:       time.Now().UTC(),
	}); err != nil {
		t.Fatalf("подготовка записи DLQ: %v", err)
	}

	status, err := fixture.scenario.Send(testContext(t), notification.ID)
	if err != nil || status != domain.NotificationStatusSent {
		t.Fatalf("отправка push: статус %s, %v", status, err)
	}

	entry := dlqEntry(t, notification.ID, domain.ChannelPush)
	if entry.State != domain.DlqStateResolved || entry.ResolvedAt == nil {
		t.Errorf("запись DLQ не закрыта: %s", entry.State)
	}

	rows := outboxRows(t, notification.ID)
	if len(rows) != 1 || rows[0].EventType != outbox.EventSent {
		t.Fatalf("события Outbox: %+v", rows)
	}
}

func TestFinalizeRollbackKeepsStatus(t *testing.T) {
	requirePool(t)
	failing := func(context.Context, ports.Tx, sending.AttemptResult) error {
		return errors.New("сбой побочного эффекта")
	}
	fixture := newFinalizeFixture(t, failing)

	eventID := newUUID(t)
	notification := insertNotification(t, testPool, eventID, domain.RecipientID(nextOrderID()), domain.ChannelPush, domain.EventTypeOrderAssigned, domain.TemplateOrderAssignedPush)

	if _, err := fixture.scenario.Send(testContext(t), notification.ID); err == nil {
		t.Fatal("ожидалась ошибка фиксации итога")
	}

	saved := readNotification(t, notification.ID)
	if saved.Status != domain.NotificationStatusQueued {
		t.Errorf("статус = %s, ожидался queued после отката", saved.Status)
	}
	if len(attemptsFor(t, notification.ID)) != 0 {
		t.Error("откат итога не должен оставлять запись попытки")
	}
	if len(outboxRows(t, notification.ID)) != 0 {
		t.Error("откат итога не должен оставлять обратное событие")
	}
}

func TestDLQReplay(t *testing.T) {
	requirePool(t)
	fixture := newFinalizeFixture(t)

	eventID := newUUID(t)
	notification := insertNotification(t, testPool, eventID, domain.RecipientID(nextOrderID()), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	if _, err := fixture.scenario.Send(testContext(t), notification.ID); err != nil {
		t.Fatalf("отправка: %v", err)
	}
	entry := dlqEntry(t, notification.ID, domain.ChannelEmail)
	before := countRows(t, requirePool(t), `SELECT count(*) FROM notifications`)

	backoff, err := domain.NewBackoff([]time.Duration{10 * time.Second}, 3, 0, nil)
	if err != nil {
		t.Fatalf("расписание: %v", err)
	}
	service := dlq.NewService(dlq.Options{
		Transactions:  testPool,
		Entries:       postgres.NewDlqRepository(),
		Notifications: postgres.NewNotificationRepository(testPool),
		Backoff:       backoff,
		Clock:         clock.New(),
	})

	replayed, err := service.Replay(testContext(t), entry.ID)
	if err != nil {
		t.Fatalf("повтор записи: %v", err)
	}
	if replayed.State != domain.DlqStateReplayed || replayed.ReplayCount != 1 || replayed.LastReplayedAt == nil {
		t.Errorf("запись после повтора: %s, повторов %d", replayed.State, replayed.ReplayCount)
	}

	saved := readNotification(t, notification.ID)
	if saved.Status != domain.NotificationStatusError || saved.NextAttemptAt == nil {
		t.Errorf("строка журнала после повтора: %s, повтор %v", saved.Status, saved.NextAttemptAt)
	}
	if saved.Attempts != 1 {
		t.Errorf("счётчик попыток = %d, не должен сбрасываться", saved.Attempts)
	}
	if after := countRows(t, requirePool(t), `SELECT count(*) FROM notifications`); after != before {
		t.Error("повтор создал новую строку журнала")
	}

	if _, err := service.Replay(testContext(t), 999999); !errors.Is(err, domain.ErrDlqNotFound) {
		t.Errorf("ожидалась причина «не найдено», получено: %v", err)
	}

	if _, err := testPool.Exec(testContext(t), `UPDATE dlq_entries SET state = 'resolved', resolved_at = now() WHERE id = $1`, entry.ID); err != nil {
		t.Fatalf("подготовка разобранной записи: %v", err)
	}
	if _, err := service.Replay(testContext(t), entry.ID); !errors.Is(err, domain.ErrDlqAlreadyResolved) {
		t.Errorf("ожидалась причина «уже разобрано», получено: %v", err)
	}
}

// contractsDirForTests возвращает каталог общих схем событий.
func contractsDirForTests(t *testing.T) string {
	t.Helper()

	if dir := os.Getenv("NOTIFIER_CONTRACTS_DIR"); dir != "" {
		return dir
	}
	return "../../../courier/contracts/notifications"
}

// envelopeFor собирает конверт обратного события для проверки схемой.
func envelopeFor(record ports.OutboxRecord) []byte {
	payload := strings.TrimSpace(string(record.Payload))
	correlation := ""
	if record.CorrelationID != nil {
		correlation = ", \"correlation_id\": \"" + *record.CorrelationID + "\""
	}
	return []byte(`{"message_id":"` + record.MessageID + `","event_type":"` + record.EventType +
		`","schema_version":"` + record.SchemaVersion + `","occurred_at":"` + record.CreatedAt.UTC().Format(time.RFC3339) +
		`","aggregate_type":"` + record.AggregateType + `","aggregate_id":` + strconv.FormatInt(record.AggregateID, 10) +
		correlation + `,"payload":` + payload + `}`)
}

// newOutboxPublisher собирает публикатор Outbox на тестовых зависимостях.
func newOutboxPublisher(t *testing.T, cfg config.BrokerConfig, maxAttempts int) *outbox.Publisher {
	t.Helper()

	backoff, err := domain.NewBackoff([]time.Duration{time.Second}, maxAttempts, 0, nil)
	if err != nil {
		t.Fatalf("расписание публикатора: %v", err)
	}

	validator, err := contracts.NewValidator(contractsDirForTests(t))
	if err != nil {
		t.Fatalf("схемы событий: %v", err)
	}

	supervisor := amqp.NewSupervisor(cfg, eventLogger())

	return outbox.NewPublisher(outbox.PublisherOptions{
		Queries:        testPool,
		Transactions:   testPool,
		Events:         postgres.NewOutboxRepository(),
		Sender:         amqp.NewPublisher(cfg, supervisor, validator, eventLogger()),
		Validator:      validator,
		Backoff:        backoff,
		Clock:          clock.New(),
		Logger:         eventLogger(),
		Interval:       time.Second,
		BatchSize:      10,
		MaxAttempts:    maxAttempts,
		Lease:          time.Minute,
		PublishTimeout: 2 * time.Second,
	})
}

// insertOutboxEvent сохраняет обратное событие заданного типа.
func insertOutboxEvent(t *testing.T, eventType, payload string, notificationID int64) ports.OutboxRecord {
	t.Helper()

	record, err := postgres.NewOutboxRepository().Insert(testContext(t), testPool, ports.OutboxRecord{
		EventType:     eventType,
		SchemaVersion: "v1",
		AggregateType: "notification",
		AggregateID:   notificationID,
		Payload:       []byte(payload),
		CorrelationID: pointerString("req-outbox-0001"),
	})
	if err != nil {
		t.Fatalf("вставка обратного события: %v", err)
	}
	return record
}

// pointerString возвращает указатель на строку.
func pointerString(value string) *string { return &value }

func TestOutboxPublishesOnlyAfterBrokerAck(t *testing.T) {
	cfg := eventBrokerConfig(t)

	sink, channel := bindOutboxSink(t, cfg)

	clearPendingOutbox(t)

	notificationID := nextOrderID()
	payload := `{"event_id":"` + newUUID(t) + `","notification_id":` + strconv.FormatInt(notificationID, 10) +
		`,"order_id":42,"recipient_id":7,"channel":"email","status":"sent","attempt":1,` +
		`"occurred_at":"2026-11-22T10:00:00Z","correlation_id":"req-outbox-0001"}`
	record := insertOutboxEvent(t, outbox.EventSent, payload, notificationID)

	summary, err := newOutboxPublisher(t, cfg, 3).RunOnce(testContext(t))
	if err != nil {
		t.Fatalf("проход публикатора: %v", err)
	}
	if summary.Published != 1 {
		t.Fatalf("сводка = %+v", summary)
	}

	rows := outboxRows(t, domain.NotificationID(notificationID))
	if len(rows) != 1 || rows[0].PublishedAt == nil {
		t.Fatalf("отметка публикации не выставлена")
	}

	deadline := time.Now().Add(10 * time.Second)
	var delivery amqp091.Delivery
	var ok bool
	for time.Now().Before(deadline) {
		delivery, ok, err = channel.Get(sink, false)
		if err != nil {
			t.Fatalf("чтение потока обратных событий: %v", err)
		}
		if ok {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ok {
		t.Fatal("сообщение не появилось в потоке обратных событий")
	}
	defer func() { _ = delivery.Nack(false, true) }()

	if delivery.MessageId != record.MessageID {
		t.Errorf("MessageId = %q, ожидался %q", delivery.MessageId, record.MessageID)
	}
	if delivery.CorrelationId != "req-outbox-0001" {
		t.Errorf("CorrelationId = %q", delivery.CorrelationId)
	}
	if !strings.Contains(string(delivery.Body), "notification.sent") {
		t.Errorf("в конверте нет типа события: %s", delivery.Body)
	}
}

func TestOutboxKeepsEventWhenBrokerUnavailable(t *testing.T) {
	requirePool(t)

	broken := config.BrokerConfig{
		URL:                "amqp://notifier:notifier@127.0.0.1:1/",
		Heartbeat:          time.Second,
		ConnectTimeout:     300 * time.Millisecond,
		PublishTimeout:     500 * time.Millisecond,
		Prefetch:           1,
		MessageTTL:         time.Minute,
		MaxAttempts:        3,
		Exchange:           "events.unavailable",
		DeadLetterExchange: "events.unavailable.dlx",
		DeadLetterQueue:    "notifications.unavailable.dlq",
		OrdersStream:       "events.unavailable.orders",
		ContactsStream:     "events.unavailable.contacts",
		OrdersGroup:        "notifier",
		ContactsGroup:      "notifier-contacts",
		Routing:            map[string]string{"notification": "notifications"},
		ReconnectMin:       50 * time.Millisecond,
		ReconnectMax:       200 * time.Millisecond,
	}

	clearPendingOutbox(t)

	sentNotification := insertNotification(t, testPool, newUUID(t), domain.RecipientID(nextOrderID()), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)
	if _, err := testPool.Exec(testContext(t), `UPDATE notifications SET status = 'sent', sent_at = now() WHERE id = $1`, sentNotification.ID.Int64()); err != nil {
		t.Fatalf("подготовка отправленной строки: %v", err)
	}
	notificationID := sentNotification.ID.Int64()

	payload := `{"event_id":"` + newUUID(t) + `","notification_id":` + strconv.FormatInt(notificationID, 10) +
		`,"order_id":42,"recipient_id":7,"channel":"email","status":"sent","attempt":1,` +
		`"occurred_at":"2026-11-22T10:00:00Z","correlation_id":"req-outbox-0001"}`
	record := insertOutboxEvent(t, outbox.EventSent, payload, notificationID)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := newOutboxPublisher(t, broken, 3).RunOnce(ctx); err != nil {
		t.Fatalf("проход публикатора: %v", err)
	}

	rows := outboxRows(t, domain.NotificationID(notificationID))
	if len(rows) != 1 {
		t.Fatalf("строк Outbox = %d", len(rows))
	}
	if rows[0].PublishedAt != nil {
		t.Error("отметка публикации не должна появляться без брокера")
	}
	if rows[0].Attempts < 1 || rows[0].LastError == nil || *rows[0].LastError != outbox.CodePublishFailed {
		t.Errorf("учёт неудачной публикации: попытки %d, причина %v", rows[0].Attempts, rows[0].LastError)
	}
	_ = record

	// Сбой публикации не отменяет отправку: статус уведомления не меняется.
	if saved := readNotification(t, sentNotification.ID); saved.Status != domain.NotificationStatusSent {
		t.Errorf("статус уведомления после сбоя публикации = %s", saved.Status)
	}
}

func TestOutboxInvalidContractIsNotPublished(t *testing.T) {
	cfg := eventBrokerConfig(t)
	bindOutboxSink(t, cfg)
	clearPendingOutbox(t)

	notificationID := nextOrderID()
	insertOutboxEvent(t, outbox.EventSent, `{}`, notificationID)

	validID := nextOrderID()
	validPayload := `{"event_id":"` + newUUID(t) + `","notification_id":` + strconv.FormatInt(validID, 10) +
		`,"order_id":42,"recipient_id":7,"channel":"email","status":"sent","attempt":1,` +
		`"occurred_at":"2026-11-22T10:00:00Z","correlation_id":"req-outbox-0002"}`
	valid := insertOutboxEvent(t, outbox.EventSent, validPayload, validID)

	if _, err := newOutboxPublisher(t, cfg, 3).RunOnce(testContext(t)); err != nil {
		t.Fatalf("проход публикатора: %v", err)
	}

	invalidRows := outboxRows(t, domain.NotificationID(notificationID))
	if len(invalidRows) != 1 || invalidRows[0].PublishedAt != nil {
		t.Error("невалидное событие не должно публиковаться")
	}
	if invalidRows[0].Attempts != 3 || invalidRows[0].LastError == nil || *invalidRows[0].LastError != outbox.CodeContractInvalid {
		t.Errorf("пометка непубликуемого: попытки %d, причина %v", invalidRows[0].Attempts, invalidRows[0].LastError)
	}

	validRows := outboxRows(t, domain.NotificationID(validID))
	if len(validRows) != 1 || validRows[0].PublishedAt == nil {
		t.Errorf("исправное событие должно опубликоваться: %+v", validRows)
	}
	_ = valid
}

func TestRedriveReturnsMessageAndLimitsReturns(t *testing.T) {
	cfg := eventBrokerConfig(t)
	queue := cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup)

	body := []byte(`{"message_id":"` + newUUID(t) + `","event_type":"order.created","schema_version":"v1","payload":{}}`)

	channel := rawEventChannel(t, cfg.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := channel.PublishWithContext(ctx, "", cfg.DeadLetterQueue, false, false, amqp091.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp091.Persistent,
		MessageId:    newUUID(t),
		Headers:      amqp091.Table{"x-attempt": int64(1)},
		Body:         body,
	}); err != nil {
		t.Fatalf("подготовка сообщения DLQ: %v", err)
	}

	redriver := amqp.NewRedriver(cfg, amqp.NewSupervisor(cfg, eventLogger()), eventLogger())

	redriven, err := redriver.Redrive(testContext(t), 10)
	if err != nil {
		t.Fatalf("возврат из аварийной очереди: %v", err)
	}
	if redriven != 1 {
		t.Fatalf("возвращено = %d, ожидалось 1", redriven)
	}

	deadline := time.Now().Add(10 * time.Second)
	var delivery amqp091.Delivery
	var ok bool
	for time.Now().Before(deadline) {
		delivery, ok, err = channel.Get(queue, false)
		if err != nil {
			t.Fatalf("чтение основной очереди: %v", err)
		}
		if ok {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ok {
		t.Fatal("возвращённое сообщение не попало в основную очередь")
	}
	defer func() { _ = delivery.Nack(false, true) }()

	if value, exists := delivery.Headers["x-redriven"]; !exists || value != int64(1) {
		t.Errorf("x-redriven = %v", value)
	}
	if _, exists := delivery.Headers["x-attempt"]; exists {
		t.Error("счётчик попыток должен обнуляться при возврате")
	}

	limitedBody := []byte(`{"message_id":"` + newUUID(t) + `","event_type":"order.created","schema_version":"v1","payload":{}}`)
	if opErr := channel.PublishWithContext(ctx, "", cfg.DeadLetterQueue, false, false, amqp091.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp091.Persistent,
		MessageId:    newUUID(t),
		Headers:      amqp091.Table{"x-redriven": int64(cfg.MaxAttempts)},
		Body:         limitedBody,
	}); opErr != nil {
		t.Fatalf("подготовка сообщения с исчерпанным пределом: %v", opErr)
	}

	redriven, err = redriver.Redrive(testContext(t), 10)
	if err != nil || redriven != 0 {
		t.Fatalf("сообщение с исчерпанным пределом возвращено: %d, %v", redriven, err)
	}
}

func TestPurgeKeepsWorkingList(t *testing.T) {
	requirePool(t)

	entries := postgres.NewDlqRepository()
	now := time.Now().UTC()
	old := now.Add(-72 * time.Hour)

	oldResolved := ports.DlqRecord{
		NotificationID: domain.NotificationID(nextOrderID()), Channel: domain.ChannelEmail,
		State: domain.DlqStateResolved, EventID: domain.EventID(newUUID(t)), EventType: domain.EventTypeOrderCreated,
		RecipientID: domain.RecipientID(nextOrderID()), RecipientRole: domain.RecipientRoleSender,
		FailedAt: old, ResolvedAt: &old,
	}
	if _, err := entries.Insert(testContext(t), testPool, oldResolved); err != nil {
		t.Fatalf("подготовка разобранной записи: %v", err)
	}

	freshResolved := oldResolved
	freshResolved.NotificationID = domain.NotificationID(nextOrderID())
	freshResolved.EventID = domain.EventID(newUUID(t))
	freshResolved.FailedAt = now
	freshResolved.ResolvedAt = &now
	if _, err := entries.Insert(testContext(t), testPool, freshResolved); err != nil {
		t.Fatalf("подготовка свежей записи: %v", err)
	}

	oldOpen := oldResolved
	oldOpen.NotificationID = domain.NotificationID(nextOrderID())
	oldOpen.EventID = domain.EventID(newUUID(t))
	oldOpen.State = domain.DlqStateOpen
	oldOpen.ResolvedAt = nil
	if _, err := entries.Insert(testContext(t), testPool, oldOpen); err != nil {
		t.Fatalf("подготовка открытой записи: %v", err)
	}

	if _, err := testPool.Exec(testContext(t), `INSERT INTO inbox_messages (message_id, consumer, stream, status, received_at, created_at)
		VALUES ($1::uuid, 'purge-test', 'events.test.orders', 'processed', $2, $2)`, newUUID(t), old); err != nil {
		t.Fatalf("подготовка старого Inbox: %v", err)
	}

	before := countRows(t, requirePool(t), `SELECT count(*) FROM notifications`)

	purger := maintenance.NewPurger(testPool, postgres.NewMaintenanceRepository(), clock.New(), maintenance.Retention{
		DLQ:           time.Hour,
		Inbox:         time.Hour,
		Notifications: 90 * 24 * time.Hour,
		Push:          30 * 24 * time.Hour,
		Dedup:         30 * 24 * time.Hour,
	})

	counts, err := purger.Purge(testContext(t))
	if err != nil {
		t.Fatalf("очистка: %v", err)
	}
	if counts.DLQ != 1 {
		t.Errorf("удалено разобранных записей = %d, ожидалась 1", counts.DLQ)
	}
	if counts.Inbox < 1 {
		t.Errorf("старые записи Inbox не удалены: %d", counts.Inbox)
	}
	if after := countRows(t, requirePool(t), `SELECT count(*) FROM notifications`); after != before {
		t.Error("очистка затронула свежий журнал уведомлений")
	}
	if got := countRows(t, requirePool(t), `SELECT count(*) FROM dlq_entries WHERE notification_id = $1`, oldOpen.NotificationID.Int64()); got != 1 {
		t.Error("открытая запись DLQ удалена")
	}
	if got := countRows(t, requirePool(t), `SELECT count(*) FROM dlq_entries WHERE notification_id = $1`, freshResolved.NotificationID.Int64()); got != 1 {
		t.Error("свежая разобранная запись удалена")
	}
}

// bindOutboxSink объявляет очередь потока обратных событий.
func bindOutboxSink(t *testing.T, cfg config.BrokerConfig) (string, *amqp091.Channel) {
	t.Helper()

	declareEventTopology(t, cfg)

	sink := cfg.DeadLetterQueue + ".sink"
	channel := rawEventChannel(t, cfg.URL)

	if _, err := channel.QueueDeclare(sink, true, false, false, false, nil); err != nil {
		t.Fatalf("очередь потока обратных событий: %v", err)
	}
	if err := channel.QueueBind(sink, "notifications.#", cfg.Exchange, false, nil); err != nil {
		t.Fatalf("привязка очереди обратных событий: %v", err)
	}

	t.Cleanup(func() {
		_, _ = channel.QueueDelete(sink, false, false, false)
	})

	return sink, channel
}

// clearPendingOutbox выводит из игры строки прошлых проверок.
func clearPendingOutbox(t *testing.T) {
	t.Helper()

	if _, err := testPool.Exec(testContext(t),
		`UPDATE outbox_messages SET published_at = now() WHERE published_at IS NULL`); err != nil {
		t.Fatalf("изоляция строк Outbox: %v", err)
	}
}
