package integration_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"github.com/sergey126992/courier-notifier/internal/app/events"
	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/amqp"
	"github.com/sergey126992/courier-notifier/internal/infra/clock"
	"github.com/sergey126992/courier-notifier/internal/infra/contracts"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/ports"
	"github.com/sergey126992/courier-notifier/internal/worker"
)

// eventBrokerURL возвращает адрес тестового брокера или пропускает проверку.
func eventBrokerURL(t *testing.T) string {
	t.Helper()

	url := os.Getenv("NOTIFIER_TEST_RABBITMQ_URL")
	if url == "" {
		t.Skip("нет NOTIFIER_TEST_RABBITMQ_URL: проверки пути события пропущены")
	}

	return url
}

// eventReader загружает общие схемы событий.
func eventReader(t *testing.T) *contracts.Validator {
	t.Helper()

	dir := os.Getenv("NOTIFIER_CONTRACTS_DIR")
	if dir == "" {
		dir = "../../../courier/contracts/notifications"
	}

	validator, err := contracts.NewValidator(dir)
	if err != nil {
		t.Skipf("каталог общих схем недоступен: %v", err)
	}

	return validator
}

// eventBrokerConfig собирает настройки брокера с уникальными именами.
func eventBrokerConfig(t *testing.T) config.BrokerConfig {
	t.Helper()

	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)

	cfg := config.BrokerConfig{
		URL:                eventBrokerURL(t),
		Heartbeat:          30 * time.Second,
		ConnectTimeout:     5 * time.Second,
		PublishTimeout:     10 * time.Second,
		Prefetch:           10,
		MessageTTL:         2 * time.Minute,
		MaxAttempts:        3,
		Exchange:           "events.test." + suffix,
		DeadLetterExchange: "events.test.dlx." + suffix,
		DeadLetterQueue:    "notifications.test.dlq." + suffix,
		OrdersStream:       "events." + suffix + ".orders",
		ContactsStream:     "events." + suffix + ".contacts",
		OrdersGroup:        "notifier",
		ContactsGroup:      "notifier-contacts",
		Routing: map[string]string{
			"order":        "orders",
			"courier":      "orders",
			"user":         "contacts",
			"notification": "notifications",
		},
		ReconnectMin: 100 * time.Millisecond,
		ReconnectMax: 2 * time.Second,
	}

	t.Cleanup(func() { cleanupEventTopology(t, cfg) })

	declareEventTopology(t, cfg)

	return cfg
}

// declareEventTopology объявляет топологию проверки.
func declareEventTopology(t *testing.T, cfg config.BrokerConfig) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := amqp.NewTopology(cfg).Declare(ctx, amqp.BuildTopology(cfg)); err != nil {
		t.Fatalf("объявление топологии: %v", err)
	}
}

// cleanupEventTopology удаляет объекты проверки; ошибки уборки не влияют на итог.
func cleanupEventTopology(t *testing.T, cfg config.BrokerConfig) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := amqp.Dial(ctx, cfg.URL)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()

	channel, err := conn.Channel()
	if err != nil {
		return
	}
	defer func() { _ = channel.Close() }()

	for _, queue := range []string{
		cfg.DeadLetterQueue,
		cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup),
		cfg.QueueName(cfg.ContactsStream, cfg.ContactsGroup),
	} {
		_, _ = channel.QueueDelete(queue, false, false, false)
	}
	for _, exchange := range []string{cfg.Exchange, cfg.DeadLetterExchange} {
		_ = channel.ExchangeDelete(exchange, false, false)
	}
}

// eventLogger собирает журнал в никуда: проверки не зависят от вывода.
func eventLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newEventPublisher создаёт публикатор с проверкой конверта.
func newEventPublisher(t *testing.T, cfg config.BrokerConfig) *amqp.Publisher {
	t.Helper()

	supervisor := amqp.NewSupervisor(cfg, eventLogger())

	return amqp.NewPublisher(cfg, supervisor, eventReader(t), eventLogger())
}

// runningConsumer — запущенный потребитель потока.
type runningConsumer struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// stop останавливает потребитель и ждёт завершения начатых сообщений.
func (c *runningConsumer) stop() {
	c.cancel()

	select {
	case <-c.done:
	case <-time.After(15 * time.Second):
	}
}

// startStreamConsumer запускает потребитель очереди с реальным сценарием.
func startStreamConsumer(t *testing.T, cfg config.BrokerConfig, queue, consumerName, stream string, processor events.Processor) *runningConsumer {
	t.Helper()

	logger := eventLogger()
	supervisor := amqp.NewSupervisor(cfg, logger)
	retry := amqp.NewRepublisher(cfg, supervisor)

	handler := events.NewConsumer(events.ConsumerOptions{
		Reader:       eventReader(t),
		Processor:    processor,
		Inbox:        postgres.NewInboxRepository(),
		Transactions: requirePool(t),
		Clock:        clock.New(),
		Logger:       logger,
		ConsumerName: consumerName,
		Stream:       stream,
	})

	consumer := worker.NewConsumer(
		amqp.NewOpener(cfg, supervisor, queue, logger),
		logger,
		worker.Options{
			ShutdownTimeout: 5 * time.Second,
			MaxAttempts:     cfg.MaxAttempts,
			MaxInFlight:     cfg.Prefetch,
			Retry:           retry,
		},
	)

	ctx, cancel := context.WithCancel(context.Background())
	instance := &runningConsumer{cancel: cancel, done: make(chan struct{})}

	go func() {
		defer close(instance.done)
		_, _ = consumer.Consume(ctx, handler.Handle)
	}()

	t.Cleanup(instance.stop)

	return instance
}

// orderProcessor собирает сценарий события заказа на тестовой базе.
func orderProcessor(consumerName, stream string) *events.OrderProcessor {
	return events.NewOrderProcessor(events.OrderOptions{
		Transactions:  testPool,
		Notifications: postgres.NewNotificationRepository(testPool),
		Inbox:         postgres.NewInboxRepository(),
		Dedup:         postgres.NewDedupRepository(),
		Policy:        domain.DefaultPolicy(),
		Enabled:       domain.DefaultEnabledChannelSet(),
		Clock:         clock.New(),
		ConsumerName:  consumerName,
		Stream:        stream,
	})
}

// contactProcessor собирает сценарий события контактов на тестовой базе.
func contactProcessor(consumerName, stream string) *events.ContactProcessor {
	return events.NewContactProcessor(events.ContactOptions{
		Transactions: testPool,
		Contacts:     postgres.NewContactRepository(),
		Inbox:        postgres.NewInboxRepository(),
		Clock:        clock.New(),
		ConsumerName: consumerName,
		Stream:       stream,
	})
}

// publishEvent публикует готовый конверт события.
func publishEvent(t *testing.T, publisher *amqp.Publisher, eventType, messageID string, body []byte) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	err := publisher.Publish(ctx, ports.Event{
		MessageID:     messageID,
		EventType:     eventType,
		SchemaVersion: "v1",
		CorrelationID: "req-0123456789abcdef",
		OccurredAt:    time.Now().UTC(),
		Body:          body,
	})
	if err != nil {
		t.Fatalf("публикация %s: %v", eventType, err)
	}
}

// rawEventChannel открывает канал для публикации в обход проверки схемы.
func rawEventChannel(t *testing.T, url string) *amqp091.Channel {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := amqp.Dial(ctx, url)
	if err != nil {
		t.Fatalf("соединение с брокером: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	channel, err := conn.Channel()
	if err != nil {
		t.Fatalf("канал брокера: %v", err)
	}
	t.Cleanup(func() { _ = channel.Close() })

	return channel
}

// waitEventCondition ждёт выполнения условия с явным сроком.
func waitEventCondition(t *testing.T, reason string, condition func() bool) {
	t.Helper()

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}

	t.Fatalf("условие не выполнено за 20s: %s", reason)
}

// queueDepth возвращает число готовых сообщений очереди.
func queueDepth(t *testing.T, url, queue string) int {
	t.Helper()

	return queueDepthOn(t, rawEventChannel(t, url), queue)
}

// queueDepthOn возвращает глубину очереди на открытом канале.
func queueDepthOn(t *testing.T, channel *amqp091.Channel, queue string) int {
	t.Helper()

	state, err := channel.QueueDeclarePassive(queue, true, false, false, false, nil)
	if err != nil {
		t.Fatalf("состояние очереди %s: %v", queue, err)
	}

	return state.Messages
}

var orderSequence atomic.Int64

// nextOrderID выдаёт уникальный идентификатор заказа для проверки.
func nextOrderID() int64 {
	return time.Now().UnixNano()/1000 + orderSequence.Add(1)
}

// orderCreatedBody собирает конверт события создания заказа.
func orderCreatedBody(messageID, eventID string, orderID, senderID int64) []byte {
	const layout = "2006-01-02T15:04:05Z07:00"
	occurredAt := time.Now().UTC().Format(layout)

	return []byte(fmt.Sprintf(`{
		"message_id": %q,
		"event_type": "order.created",
		"schema_version": "v1",
		"correlation_id": "req-0123456789abcdef",
		"occurred_at": %q,
		"aggregate_type": "order",
		"aggregate_id": %d,
		"payload": {
			"event_id": %q,
			"order_id": %d,
			"tracking_code": "KRG-TEST-%d",
			"sender_id": %d,
			"status": "created",
			"occurred_at": %q,
			"locale": "ru"
		}
	}`, messageID, occurredAt, orderID, eventID, orderID, orderID, senderID, occurredAt))
}

// contactBody собирает конверт события контактов.
func contactBody(messageID, eventID string, userID int64, email string) []byte {
	const layout = "2006-01-02T15:04:05Z07:00"
	occurredAt := time.Now().UTC().Format(layout)

	return []byte(fmt.Sprintf(`{
		"message_id": %q,
		"event_type": "user.contact_changed",
		"schema_version": "v1",
		"occurred_at": %q,
		"aggregate_type": "user",
		"aggregate_id": %d,
		"payload": {
			"event_id": %q,
			"user_id": %d,
			"email": %q,
			"locale": "ru",
			"occurred_at": %q
		}
	}`, messageID, occurredAt, userID, eventID, userID, email, occurredAt))
}

// countNotificationsByEvent считает строки журнала события.
func countNotificationsByEvent(t *testing.T, eventID string) int {
	t.Helper()

	return countRows(t, requirePool(t), `SELECT count(*) FROM notifications WHERE event_id = $1::uuid`, eventID)
}

// inboxState читает состояние и код причины входящего сообщения.
func inboxState(t *testing.T, messageID string) (string, string) {
	t.Helper()

	var status, code string
	err := requirePool(t).QueryRow(testContext(t),
		`SELECT status, COALESCE(error_code, '') FROM inbox_messages WHERE message_id = $1::uuid`,
		messageID).Scan(&status, &code)
	if err != nil {
		return "", ""
	}

	return status, code
}

func TestOrderEventCreatesJournalRows(t *testing.T) {
	requirePool(t)
	cfg := eventBrokerConfig(t)
	queue := cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup)

	startStreamConsumer(t, cfg, queue, cfg.OrdersGroup, cfg.OrdersStream,
		orderProcessor(cfg.OrdersGroup, cfg.OrdersStream))

	messageID := newUUID(t)
	eventID := newUUID(t)
	orderID := nextOrderID()

	publishEvent(t, newEventPublisher(t, cfg), "order.created", messageID,
		orderCreatedBody(messageID, eventID, orderID, 7))

	waitEventCondition(t, "строка журнала не создана", func() bool {
		return countNotificationsByEvent(t, eventID) == 1
	})

	var channel, role, template, status string
	err := testPool.QueryRow(testContext(t),
		`SELECT channel, recipient_role, template, status FROM notifications WHERE event_id = $1::uuid`,
		eventID).Scan(&channel, &role, &template, &status)
	if err != nil {
		t.Fatalf("чтение строки журнала: %v", err)
	}
	if channel != "email" || role != "sender" || template != "order_created_email" || status != "created" {
		t.Errorf("строка журнала = %s/%s/%s/%s", channel, role, template, status)
	}

	waitEventCondition(t, "очередь заказов не опустела", func() bool {
		return queueDepth(t, cfg.URL, queue) == 0
	})

	if got, code := inboxState(t, messageID); got != "processed" || code != "" {
		t.Errorf("состояние Inbox = %q/%q, ожидалось processed", got, code)
	}
}

func TestContactEventUpsertsContact(t *testing.T) {
	requirePool(t)
	cfg := eventBrokerConfig(t)
	queue := cfg.QueueName(cfg.ContactsStream, cfg.ContactsGroup)

	startStreamConsumer(t, cfg, queue, cfg.ContactsGroup, cfg.ContactsStream,
		contactProcessor(cfg.ContactsGroup, cfg.ContactsStream))

	messageID := newUUID(t)
	eventID := newUUID(t)
	userID := nextOrderID()
	email := "recipient@example.test"

	publishEvent(t, newEventPublisher(t, cfg), "user.contact_changed", messageID,
		contactBody(messageID, eventID, userID, email))

	waitEventCondition(t, "контакт не сохранён", func() bool {
		var stored string
		err := testPool.QueryRow(testContext(t),
			`SELECT email FROM recipient_contacts WHERE user_id = $1`, userID).Scan(&stored)
		return err == nil && stored == email
	})

	if got, _ := inboxState(t, messageID); got != "processed" {
		t.Errorf("состояние Inbox = %q, ожидалось processed", got)
	}

	// Повтор того же сообщения не создаёт вторую строку контакта.
	publishEvent(t, newEventPublisher(t, cfg), "user.contact_changed", messageID,
		contactBody(messageID, eventID, userID, email))

	waitEventCondition(t, "очередь контактов не опустела", func() bool {
		return queueDepth(t, cfg.URL, queue) == 0
	})

	if got := countRows(t, requirePool(t),
		`SELECT count(*) FROM recipient_contacts WHERE user_id = $1`, userID); got != 1 {
		t.Errorf("строк контакта = %d, ожидалась 1", got)
	}
}

func TestDuplicateEventHasSingleEffect(t *testing.T) {
	requirePool(t)
	cfg := eventBrokerConfig(t)
	queue := cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup)

	startStreamConsumer(t, cfg, queue, cfg.OrdersGroup, cfg.OrdersStream,
		orderProcessor(cfg.OrdersGroup, cfg.OrdersStream))

	messageID := newUUID(t)
	eventID := newUUID(t)
	orderID := nextOrderID()
	body := orderCreatedBody(messageID, eventID, orderID, 7)

	publisher := newEventPublisher(t, cfg)
	publishEvent(t, publisher, "order.created", messageID, body)
	publishEvent(t, publisher, "order.created", messageID, body)

	waitEventCondition(t, "повтор создал второй эффект", func() bool {
		inbox := countRows(t, requirePool(t),
			`SELECT count(*) FROM inbox_messages WHERE message_id = $1::uuid AND consumer = $2`,
			messageID, cfg.OrdersGroup)
		return inbox == 1 && countNotificationsByEvent(t, eventID) == 1
	})

	waitEventCondition(t, "очередь заказов не опустела", func() bool {
		return queueDepth(t, cfg.URL, queue) == 0
	})
}

func TestTwoConsumersGiveSingleEffect(t *testing.T) {
	requirePool(t)
	cfg := eventBrokerConfig(t)
	queue := cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup)

	startStreamConsumer(t, cfg, queue, cfg.OrdersGroup, cfg.OrdersStream,
		orderProcessor(cfg.OrdersGroup, cfg.OrdersStream))
	startStreamConsumer(t, cfg, queue, cfg.OrdersGroup, cfg.OrdersStream,
		orderProcessor(cfg.OrdersGroup, cfg.OrdersStream))

	messageID := newUUID(t)
	eventID := newUUID(t)
	orderID := nextOrderID()

	publishEvent(t, newEventPublisher(t, cfg), "order.created", messageID,
		orderCreatedBody(messageID, eventID, orderID, 7))

	waitEventCondition(t, "гонка создала второй эффект", func() bool {
		return countNotificationsByEvent(t, eventID) == 1
	})

	waitEventCondition(t, "очередь заказов не опустела", func() bool {
		return queueDepth(t, cfg.URL, queue) == 0
	})

	if got := countRows(t, requirePool(t),
		`SELECT count(*) FROM inbox_messages WHERE message_id = $1::uuid`, messageID); got != 1 {
		t.Errorf("записей Inbox = %d, ожидалась 1", got)
	}
}

func TestInvalidEventIsMarkedAndAcked(t *testing.T) {
	requirePool(t)
	cfg := eventBrokerConfig(t)
	queue := cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup)

	startStreamConsumer(t, cfg, queue, cfg.OrdersGroup, cfg.OrdersStream,
		orderProcessor(cfg.OrdersGroup, cfg.OrdersStream))

	messageID := newUUID(t)
	body := []byte(fmt.Sprintf(`{
		"message_id": %q,
		"event_type": "order.unknown",
		"schema_version": "v1",
		"occurred_at": "2026-11-22T10:00:00Z",
		"aggregate_type": "order",
		"aggregate_id": 1,
		"payload": {}
	}`, messageID))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	channel := rawEventChannel(t, cfg.URL)
	if err := channel.PublishWithContext(ctx, cfg.Exchange, "orders.order.unknown", false, false, amqp091.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp091.Persistent,
		MessageId:    messageID,
		Body:         body,
	}); err != nil {
		t.Fatalf("публикация невалидного события: %v", err)
	}

	waitEventCondition(t, "невалидное событие не отмечено", func() bool {
		status, code := inboxState(t, messageID)
		return status == "invalid" && code == "contract-unknown"
	})

	waitEventCondition(t, "невалидное сообщение не подтверждено", func() bool {
		return queueDepth(t, cfg.URL, queue) == 0
	})
}

func TestCancelledOrderUsesCourierFromDatabase(t *testing.T) {
	requirePool(t)

	stream := "events.test.orders"
	consumerName := "cancel-" + newUUID(t)[:8]
	processor := orderProcessor(consumerName, stream)

	ctx := testContext(t)
	const trackingTemplate = `"tracking_code":"KRG-TEST-%d"`

	orderID := nextOrderID()
	senderID := int64(7)
	courierID := int64(15)

	assignedEventID := newUUID(t)
	assigned := ports.InboundEvent{
		MessageID:     newUUID(t),
		EventType:     "order.assigned",
		SchemaVersion: "v1",
		CorrelationID: "req-0123456789abcdef",
		OccurredAt:    time.Now().UTC(),
		Payload: []byte(fmt.Sprintf(`{"event_id":%q,"order_id":%d,%s,"sender_id":%d,"courier_id":%d,"assignment_id":900,"status":"assigned","occurred_at":"2026-11-22T10:00:00Z","locale":"ru"}`,
			assignedEventID, orderID, fmt.Sprintf(trackingTemplate, orderID), senderID, courierID)),
	}
	if _, err := processor.Process(ctx, assigned); err != nil {
		t.Fatalf("назначение курьера: %v", err)
	}

	// Отмена без courier_id: курьер берётся из последней записи заказа.
	cancelledEventID := newUUID(t)
	cancelled := ports.InboundEvent{
		MessageID:     newUUID(t),
		EventType:     "order.cancelled",
		SchemaVersion: "v1",
		CorrelationID: "req-0123456789abcdef",
		OccurredAt:    time.Now().UTC(),
		Payload: []byte(fmt.Sprintf(`{"event_id":%q,"order_id":%d,%s,"sender_id":%d,"status":"cancelled","occurred_at":"2026-11-22T10:05:00Z","locale":"ru"}`,
			cancelledEventID, orderID, fmt.Sprintf(trackingTemplate, orderID), senderID)),
	}

	result, err := processor.Process(ctx, cancelled)
	if err != nil {
		t.Fatalf("отмена заказа: %v", err)
	}
	if result.Status != "processed" || result.Created != 2 {
		t.Errorf("итог отмены = %+v, ожидалось processed и 2 строки", result)
	}

	if got := countRows(t, requirePool(t),
		`SELECT count(*) FROM notifications WHERE event_id = $1::uuid AND recipient_role = 'courier' AND channel = 'push' AND recipient_id = $2`,
		cancelledEventID, courierID); got != 1 {
		t.Errorf("push курьеру по отмене = %d, ожидалось 1", got)
	}
	if got := countRows(t, requirePool(t),
		`SELECT count(*) FROM notifications WHERE event_id = $1::uuid AND recipient_role = 'sender' AND channel = 'email'`,
		cancelledEventID); got != 1 {
		t.Errorf("email отправителю по отмене = %d, ожидалось 1", got)
	}

	// Отмена заказа без назначения: push курьеру не создаётся.
	orderWithoutCourier := nextOrderID()
	withoutCourierEventID := newUUID(t)
	withoutCourier := ports.InboundEvent{
		MessageID:     newUUID(t),
		EventType:     "order.cancelled",
		SchemaVersion: "v1",
		CorrelationID: "req-0123456789abcdef",
		OccurredAt:    time.Now().UTC(),
		Payload: []byte(fmt.Sprintf(`{"event_id":%q,"order_id":%d,%s,"sender_id":%d,"status":"cancelled","occurred_at":"2026-11-22T10:10:00Z","locale":"ru"}`,
			withoutCourierEventID, orderWithoutCourier, fmt.Sprintf(trackingTemplate, orderWithoutCourier), senderID)),
	}

	if _, err := processor.Process(ctx, withoutCourier); err != nil {
		t.Fatalf("отмена без назначения: %v", err)
	}
	if got := countRows(t, requirePool(t),
		`SELECT count(*) FROM notifications WHERE event_id = $1::uuid AND recipient_role = 'courier'`,
		withoutCourierEventID); got != 0 {
		t.Errorf("push курьеру без назначения = %d, ожидалось 0", got)
	}
}

func TestOrderEventWithoutRulesIsSkipped(t *testing.T) {
	requirePool(t)

	policy, err := domain.NewPolicy(nil)
	if err != nil {
		t.Fatalf("пустая политика: %v", err)
	}

	processor := events.NewOrderProcessor(events.OrderOptions{
		Transactions:  testPool,
		Notifications: postgres.NewNotificationRepository(testPool),
		Inbox:         postgres.NewInboxRepository(),
		Dedup:         postgres.NewDedupRepository(),
		Policy:        policy,
		Enabled:       domain.DefaultEnabledChannelSet(),
		Clock:         clock.New(),
		ConsumerName:  "no-rules-" + newUUID(t)[:8],
		Stream:        "events.test.orders",
	})

	eventID := newUUID(t)
	orderID := nextOrderID()

	result, err := processor.Process(testContext(t), ports.InboundEvent{
		MessageID:     newUUID(t),
		EventType:     "order.created",
		SchemaVersion: "v1",
		OccurredAt:    time.Now().UTC(),
		Payload: []byte(fmt.Sprintf(`{"event_id":%q,"order_id":%d,"tracking_code":"KRG-TEST-%d","sender_id":7,"status":"created","occurred_at":"2026-11-22T10:00:00Z","locale":"ru"}`,
			eventID, orderID, orderID)),
	})
	if err != nil {
		t.Fatalf("событие без правил: %v", err)
	}
	if result.Status != "skipped" || result.ErrorCode != events.CodeNoRules || result.Created != 0 {
		t.Errorf("итог = %+v, ожидалось skipped/no-rules без строк", result)
	}
	if got := countNotificationsByEvent(t, eventID); got != 0 {
		t.Errorf("строк журнала = %d, ожидалось 0", got)
	}
}

// runDockerBroker выполняет команду docker для проверки перезапуска брокера.
func runDockerBroker(t *testing.T, container string, args ...string) {
	t.Helper()

	command := exec.CommandContext(context.Background(), "docker", append([]string{args[0], container}, args[1:]...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("docker %v: %v (%s)", args, err, strings.TrimSpace(string(output)))
	}
}

// waitEventBroker ждёт готовности брокера после перезапуска.
func waitEventBroker(t *testing.T, url string) {
	t.Helper()

	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		conn, err := amqp.Dial(ctx, url)
		cancel()
		if err == nil {
			_ = conn.Close()
			return
		}
		time.Sleep(500 * time.Millisecond)
	}

	t.Fatal("брокер не поднялся за 90s")
}

// TestBrokerRestartDoesNotLoseMessages проверяет, что durable-очередь и
// постоянное сообщение переживают перезапуск брокера, а приём возобновляется.
func TestBrokerRestartDoesNotLoseMessages(t *testing.T) {
	container := os.Getenv("NOTIFIER_TEST_RABBITMQ_CONTAINER")
	if container == "" || os.Getenv("NOTIFIER_TEST_RABBITMQ_RESTART") != "1" {
		// Перезапуск общего контейнера мешает другим пакетам: сценарий
		// выполняется отдельным прогоном с NOTIFIER_TEST_RABBITMQ_RESTART=1.
		t.Skip("перезапуск брокера проверяется отдельным прогоном: NOTIFIER_TEST_RABBITMQ_RESTART=1")
	}

	requirePool(t)
	cfg := eventBrokerConfig(t)
	queue := cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup)

	messageID := newUUID(t)
	eventID := newUUID(t)
	orderID := nextOrderID()

	publishEvent(t, newEventPublisher(t, cfg), "order.created", messageID,
		orderCreatedBody(messageID, eventID, orderID, 7))

	runDockerBroker(t, container, "stop", "--time", "20")
	runDockerBroker(t, container, "start")
	waitEventBroker(t, cfg.URL)

	declareEventTopology(t, cfg)

	startStreamConsumer(t, cfg, queue, cfg.OrdersGroup, cfg.OrdersStream,
		orderProcessor(cfg.OrdersGroup, cfg.OrdersStream))

	waitEventCondition(t, "сообщение потеряно при перезапуске брокера", func() bool {
		return countNotificationsByEvent(t, eventID) == 1
	})
}
