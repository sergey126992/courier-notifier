package amqp_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/infra/amqp"
	"github.com/sergey126992/courier-notifier/internal/infra/contracts"
	"github.com/sergey126992/courier-notifier/internal/ports"
	"github.com/sergey126992/courier-notifier/internal/worker"
)

// brokerURL возвращает адрес тестового брокера или пропускает проверку.
func brokerURL(t *testing.T) string {
	t.Helper()

	url := os.Getenv("NOTIFIER_TEST_RABBITMQ_URL")
	if url == "" {
		t.Skip("нет NOTIFIER_TEST_RABBITMQ_URL: проверки брокера на контейнере пропущены")
	}

	return url
}

// brokerConfig собирает настройки с уникальными именами и убирает их после проверки.
func brokerConfig(t *testing.T) config.BrokerConfig {
	t.Helper()

	cfg := testBrokerConfig()
	cfg.URL = brokerURL(t)

	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	cfg.Exchange = cfg.Exchange + "." + suffix
	cfg.DeadLetterExchange = cfg.DeadLetterExchange + "." + suffix
	cfg.DeadLetterQueue = cfg.DeadLetterQueue + "." + suffix
	// Домен потока — последний сегмент, поэтому уникальность добавляется в середину.
	cfg.OrdersStream = "events." + suffix + ".orders"
	cfg.ContactsStream = "events." + suffix + ".contacts"
	cfg.Prefetch = 2

	t.Cleanup(func() { cleanup(t, cfg) })

	return cfg
}

// cleanup удаляет очереди и обмены проверки; ошибки уборки не влияют на итог.
func cleanup(t *testing.T, cfg config.BrokerConfig) {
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

	queues := []string{
		cfg.DeadLetterQueue,
		cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup),
		cfg.QueueName(cfg.ContactsStream, cfg.ContactsGroup),
	}
	for _, queue := range queues {
		_, _ = channel.QueueDelete(queue, false, false, false)
	}

	for _, exchange := range []string{cfg.Exchange, cfg.DeadLetterExchange} {
		_ = channel.ExchangeDelete(exchange, false, false)
	}
}

// declareTopology объявляет топологию проверки.
func declareTopology(t *testing.T, cfg config.BrokerConfig) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := amqp.NewTopology(cfg).Declare(ctx, amqp.BuildTopology(cfg)); err != nil {
		t.Fatalf("объявление топологии: %v", err)
	}
}

// rawChannel открывает канал для проверок состояния очередей.
func rawChannel(t *testing.T, url string) *amqp091.Channel {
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

// waitForPolling ждёт выполнения условия с явным сроком.
func waitForPolling(t *testing.T, reason string, condition func() bool) {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}

	t.Fatalf("условие не выполнено за 10s: %s", reason)
}

// queueDepth возвращает число готовых сообщений очереди.
func queueDepth(t *testing.T, channel *amqp091.Channel, queue string) int {
	t.Helper()

	state, err := channel.QueueDeclarePassive(queue, true, false, false, false, nil)
	if err != nil {
		t.Fatalf("состояние очереди %s: %v", queue, err)
	}

	return state.Messages
}

// newEvent собирает событие для публикации.
func newEvent(eventType, messageID string) ports.Event {
	body := fmt.Sprintf(`{"message_id":%q,"event_type":%q,"schema_version":"v1","payload":{"event_id":%q}}`, messageID, eventType, messageID)

	return ports.Event{
		MessageID:     messageID,
		EventType:     eventType,
		SchemaVersion: "v1",
		CorrelationID: "req-0123456789abcdef",
		OccurredAt:    time.Now().UTC(),
		Body:          []byte(body),
	}
}

// newPublisher создаёт публикатор без проверки схемы.
func newPublisher(cfg config.BrokerConfig, validator ports.EnvelopeValidator) *amqp.Publisher {
	return amqp.NewPublisher(cfg, amqp.NewSupervisor(cfg, nil), validator, nil)
}

func TestDeclareIdempotentAndArguments(t *testing.T) {
	cfg := brokerConfig(t)

	declareTopology(t, cfg)
	declareTopology(t, cfg)

	spec := amqp.BuildTopology(cfg)
	mutated := amqp.BuildTopology(cfg)
	mutated.Queues[1].Arguments = cfg.QueueArguments(mutated.Queues[1].Name)
	mutated.Queues[1].Arguments["x-message-ttl"] = cfg.MessageTTLMilliseconds() + 1000

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := amqp.NewTopology(cfg).Declare(ctx, mutated)
	if err == nil {
		t.Fatal("расхождение аргументов очереди должно быть ошибкой")
	}
	if !strings.Contains(err.Error(), mutated.Queues[1].Name) {
		t.Errorf("ошибка не называет элемент: %v", err)
	}
	if !strings.Contains(err.Error(), "406") {
		t.Errorf("ошибка не содержит код причины брокера: %v", err)
	}

	// Обе рабочие очереди объявлены с ожидаемыми аргументами.
	if err := amqp.NewTopology(cfg).Declare(ctx, spec); err != nil {
		t.Fatalf("повторное объявление с ожидаемыми аргументами: %v", err)
	}
}

func TestRoutingDeliversToOwnQueueOnly(t *testing.T) {
	cfg := brokerConfig(t)
	declareTopology(t, cfg)

	publisher := newPublisher(cfg, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := publisher.Publish(ctx, newEvent("order.created", "11111111-1111-4111-8111-111111111111")); err != nil {
		t.Fatalf("публикация события заказа: %v", err)
	}
	if err := publisher.Publish(ctx, newEvent("user.contact_changed", "22222222-2222-4222-8222-222222222222")); err != nil {
		t.Fatalf("публикация события контактов: %v", err)
	}

	channel := rawChannel(t, cfg.URL)
	orders := cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup)
	contacts := cfg.QueueName(cfg.ContactsStream, cfg.ContactsGroup)

	if got := queueDepth(t, channel, orders); got != 1 {
		t.Errorf("в очереди заказов сообщений = %d, ожидалось 1", got)
	}
	if got := queueDepth(t, channel, contacts); got != 1 {
		t.Errorf("в очереди контактов сообщений = %d, ожидалось 1", got)
	}
}

func TestPublishWithAckAndProperties(t *testing.T) {
	cfg := brokerConfig(t)
	declareTopology(t, cfg)

	publisher := newPublisher(cfg, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	event := newEvent("order.created", "33333333-3333-4333-8333-333333333333")
	if err := publisher.Publish(ctx, event); err != nil {
		t.Fatalf("публикация с подтверждением: %v", err)
	}

	channel := rawChannel(t, cfg.URL)
	queue := cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup)

	waitForPolling(t, "сообщение не появилось в очереди заказов", func() bool {
		return queueDepth(t, channel, queue) == 1
	})

	delivery, ok, err := channel.Get(queue, false)
	if err != nil || !ok {
		t.Fatalf("чтение сообщения: %v (ok=%v)", err, ok)
	}
	defer func() { _ = delivery.Nack(false, true) }()

	if delivery.MessageId != event.MessageID {
		t.Errorf("MessageId = %q, ожидался %q", delivery.MessageId, event.MessageID)
	}
	if delivery.CorrelationId != event.CorrelationID {
		t.Errorf("CorrelationId = %q", delivery.CorrelationId)
	}
	if delivery.ContentType != "application/json" {
		t.Errorf("ContentType = %q", delivery.ContentType)
	}
	if delivery.DeliveryMode != amqp091.Persistent {
		t.Errorf("DeliveryMode = %d, ожидался постоянный", delivery.DeliveryMode)
	}
	if delivery.Timestamp.IsZero() {
		t.Error("отметка времени сообщения не заполнена")
	}
}

func TestPublishWithoutRouteIsError(t *testing.T) {
	cfg := brokerConfig(t)

	// Обмен без привязок: сообщению некуда идти.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := amqp.Dial(ctx, cfg.URL)
	if err != nil {
		t.Fatalf("соединение с брокером: %v", err)
	}
	defer func() { _ = conn.Close() }()

	channel, err := conn.Channel()
	if err != nil {
		t.Fatalf("канал брокера: %v", err)
	}
	defer func() { _ = channel.Close() }()

	if opErr := channel.ExchangeDeclare(cfg.Exchange, "topic", true, false, false, false, nil); opErr != nil {
		t.Fatalf("объявление обмена: %v", opErr)
	}

	publisher := newPublisher(cfg, nil)
	err = publisher.Publish(ctx, newEvent("order.created", "44444444-4444-4444-8444-444444444444"))
	if !errors.Is(err, ports.ErrPublishNoRoute) {
		t.Fatalf("ожидалась ошибка отсутствия маршрута, получено: %v", err)
	}
}

func TestPublisherRejectsInvalidEnvelope(t *testing.T) {
	cfg := brokerConfig(t)
	declareTopology(t, cfg)

	dir := os.Getenv("NOTIFIER_CONTRACTS_DIR")
	if dir == "" {
		dir = "../../../../courier/contracts/notifications"
	}

	validator, err := contracts.NewValidator(dir)
	if err != nil {
		t.Skipf("схемы событий недоступны: %v", err)
	}

	publisher := newPublisher(cfg, validator)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	event := newEvent("order.created", "55555555-5555-4555-8555-555555555555")
	event.Body = []byte(`{"message_id":"не-uuid","event_type":"order.created","schema_version":"v1"}`)

	if err := publisher.Publish(ctx, event); !errors.Is(err, ports.ErrContractInvalid) {
		t.Fatalf("ожидалась ошибка контракта, получено: %v", err)
	}

	if err := publisher.Publish(ctx, newEvent("order.unknown", "66666666-6666-4666-8666-666666666666")); !errors.Is(err, ports.ErrContractUnknown) {
		t.Fatalf("ожидалась ошибка неизвестного контракта, получено: %v", err)
	}

	if err := publisher.Publish(ctx, newEvent("payment.unknown", "66666666-6666-4666-8666-666666666667")); !errors.Is(err, ports.ErrRoutingUnknown) {
		t.Fatalf("ожидалась ошибка маршрутизации, получено: %v", err)
	}

	channel := rawChannel(t, cfg.URL)
	if got := queueDepth(t, channel, cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup)); got != 0 {
		t.Errorf("невалидные события не должны публиковаться: в очереди %d", got)
	}
}

func TestSessionReconnectsAndResumes(t *testing.T) {
	cfg := brokerConfig(t)
	declareTopology(t, cfg)

	logger := newTestLogger(t)
	supervisor := amqp.NewSupervisor(cfg, logger)

	opener := amqp.NewOpener(cfg, supervisor, cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup), logger)

	received := make(chan string, 4)

	consumer := worker.NewConsumer(opener, logger, worker.Options{
		ShutdownTimeout: 2 * time.Second,
		MaxAttempts:     cfg.MaxAttempts,
		MaxInFlight:     cfg.Prefetch,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = consumer.Consume(ctx, func(_ context.Context, message ports.Message) error {
			received <- message.MessageID()
			return nil
		})
	}()

	publisher := newPublisher(cfg, nil)
	publishCtx, publishCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer publishCancel()

	if err := publisher.Publish(publishCtx, newEvent("order.created", "77777777-7777-4777-8777-777777777777")); err != nil {
		t.Fatalf("публикация до обрыва: %v", err)
	}
	waitMessage(t, received, "77777777-7777-4777-8777-777777777777")

	// Обрыв соединения: сессия должна подключиться заново и объявить топологию.
	supervisor.Reset()

	if err := publisher.Publish(publishCtx, newEvent("order.created", "88888888-8888-4888-8888-888888888888")); err != nil {
		t.Fatalf("публикация после обрыва: %v", err)
	}
	waitMessage(t, received, "88888888-8888-4888-8888-888888888888")

	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("потребитель не остановился после отмены контекста")
	}
}

func TestPrefetchIsNotExceeded(t *testing.T) {
	cfg := brokerConfig(t)
	declareTopology(t, cfg)

	logger := newTestLogger(t)
	supervisor := amqp.NewSupervisor(cfg, logger)
	opener := amqp.NewOpener(cfg, supervisor, cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup), logger)

	release := make(chan struct{})
	var current, peak atomic.Int32

	consumer := worker.NewConsumer(opener, logger, worker.Options{
		ShutdownTimeout: 2 * time.Second,
		MaxAttempts:     cfg.MaxAttempts,
		MaxInFlight:     cfg.Prefetch,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = consumer.Consume(ctx, func(context.Context, ports.Message) error {
			active := current.Add(1)
			for {
				observed := peak.Load()
				if active <= observed || peak.CompareAndSwap(observed, active) {
					break
				}
			}
			<-release
			current.Add(-1)
			return nil
		})
	}()

	publisher := newPublisher(cfg, nil)
	publishCtx, publishCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer publishCancel()

	const total = 6
	for index := 0; index < total; index++ {
		event := newEvent("order.created", fmt.Sprintf("9999999%d-9999-4999-8999-999999999999", index))
		if err := publisher.Publish(publishCtx, event); err != nil {
			t.Fatalf("публикация %d: %v", index, err)
		}
	}

	waitForPolling(t, "обработчики не заполнили пул", func() bool {
		return current.Load() == int32(cfg.Prefetch)
	})

	if got := peak.Load(); got > int32(cfg.Prefetch) {
		t.Fatalf("одновременных обработчиков = %d, prefetch %d", got, cfg.Prefetch)
	}

	close(release)

	channel := rawChannel(t, cfg.URL)
	queue := cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup)

	waitForPolling(t, "сообщения не обработаны", func() bool {
		return current.Load() == 0 && queueDepth(t, channel, queue) == 0
	})

	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("потребитель не остановился")
	}
}

func TestConsumeStopsOnContextCancel(t *testing.T) {
	cfg := brokerConfig(t)
	declareTopology(t, cfg)

	logger := newTestLogger(t)
	supervisor := amqp.NewSupervisor(cfg, logger)
	opener := amqp.NewOpener(cfg, supervisor, cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup), logger)

	consumer := worker.NewConsumer(opener, logger, worker.Options{ShutdownTimeout: 2 * time.Second, MaxAttempts: 3, MaxInFlight: 2})

	processed := make(chan string, 1)

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = consumer.Consume(ctx, func(_ context.Context, message ports.Message) error {
			processed <- message.MessageID()
			return nil
		})
	}()

	// Начатое сообщение должно дождаться решения, а не потеряться при остановке.
	publishCtx, publishCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer publishCancel()

	if err := newPublisher(cfg, nil).Publish(publishCtx, newEvent("order.created", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")); err != nil {
		t.Fatalf("публикация: %v", err)
	}
	waitMessage(t, processed, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")

	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("потребитель не остановился после отмены контекста")
	}
}

// waitMessage ждёт ожидаемый идентификатор сообщения с явным сроком.
func waitMessage(t *testing.T, received <-chan string, want string) {
	t.Helper()

	deadline := time.After(15 * time.Second)
	for {
		select {
		case got := <-received:
			if got == want {
				return
			}
		case <-deadline:
			t.Fatalf("сообщение %s не получено за 15s", want)
		}
	}
}

// newTestLogger собирает журнал в t.Log через стандартный обработчик.
func newTestLogger(t *testing.T) *slog.Logger {
	t.Helper()

	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
