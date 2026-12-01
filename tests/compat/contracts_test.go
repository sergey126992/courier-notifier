package compat_test

import (
	"slices"
	"testing"

	"github.com/sergey126992/courier-notifier/internal/app/outbox"
	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/amqp"
)

// contractExpectation — строка таблицы соответствия «контракт — тип события — поток — поля».
type contractExpectation struct {
	// File — имя файла схемы.
	File string
	// EventType — тип события из схемы.
	EventType string
	// Stream — поток брокера, в который публикуется событие.
	Stream string
	// Payload — обязательные поля payload.
	Payload []string
}

// contractTable — таблица соответствия, сверяемая с общим каталогом схем.
//
// Входящие события публикует монолит, обратные — сервис оповещений.
var contractTable = []contractExpectation{
	{
		File:      "order-created.v1.json",
		EventType: "order.created",
		Stream:    "events.orders",
		Payload:   []string{"event_id", "order_id", "tracking_code", "sender_id", "status", "occurred_at", "locale"},
	},
	{
		File:      "order-assigned.v1.json",
		EventType: "order.assigned",
		Stream:    "events.orders",
		Payload:   []string{"event_id", "order_id", "tracking_code", "sender_id", "status", "occurred_at", "locale", "courier_id", "assignment_id"},
	},
	{
		File:      "order-picked-up.v1.json",
		EventType: "order.picked_up",
		Stream:    "events.orders",
		Payload:   []string{"event_id", "order_id", "tracking_code", "sender_id", "status", "occurred_at", "locale", "courier_id", "assignment_id"},
	},
	{
		File:      "order-delivered.v1.json",
		EventType: "order.delivered",
		Stream:    "events.orders",
		Payload:   []string{"event_id", "order_id", "tracking_code", "sender_id", "status", "occurred_at", "locale", "courier_id", "assignment_id"},
	},
	{
		File:      "order-failed.v1.json",
		EventType: "order.failed",
		Stream:    "events.orders",
		Payload:   []string{"event_id", "order_id", "tracking_code", "sender_id", "status", "occurred_at", "locale", "courier_id", "assignment_id"},
	},
	{
		File:      "user-contact-changed.v1.json",
		EventType: "user.contact_changed",
		Stream:    "events.contacts",
		Payload:   []string{"event_id", "user_id", "email", "locale", "occurred_at"},
	},
	{
		File:      "notification-sent.v1.json",
		EventType: outbox.EventSent,
		Stream:    "events.notifications",
		Payload:   []string{"event_id", "notification_id", "order_id", "recipient_id", "channel", "status", "attempt", "occurred_at", "correlation_id"},
	},
	{
		File:      "notification-failed.v1.json",
		EventType: outbox.EventFailed,
		Stream:    "events.notifications",
		Payload:   []string{"event_id", "notification_id", "order_id", "recipient_id", "channel", "status", "attempt", "occurred_at", "correlation_id", "error_code"},
	},
}

// envelopeFields — обязательные поля конверта, одинаковые для всех схем.
var envelopeFields = []string{
	"message_id", "event_type", "schema_version", "aggregate_type", "aggregate_id", "occurred_at", "payload",
}

// TestContractTableMatchesSchemas сверяет таблицу соответствия с общими схемами.
func TestContractTableMatchesSchemas(t *testing.T) {
	t.Parallel()

	files := contractFiles(t)
	if len(files) != len(contractTable) {
		t.Fatalf("схем %d, строк таблицы %d", len(files), len(contractTable))
	}

	expected := make(map[string]contractExpectation, len(contractTable))
	for _, row := range contractTable {
		expected[row.File] = row
	}

	for _, path := range files {
		document := readContract(t, path)

		row, ok := expected[document.File]
		if !ok {
			t.Errorf("схема %s не описана в таблице соответствия", document.File)
			continue
		}

		if document.EventType != row.EventType {
			t.Errorf("%s: тип события %q, в таблице %q", document.File, document.EventType, row.EventType)
		}
		if document.Stream != row.Stream {
			t.Errorf("%s: поток %q, в таблице %q", document.File, document.Stream, row.Stream)
		}
		if document.SchemaVersion != "v1" {
			t.Errorf("%s: версия схемы %q, ожидалась v1", document.File, document.SchemaVersion)
		}
		if !equalSets(document.Payload, row.Payload) {
			t.Errorf("%s: обязательные поля payload %v, в таблице %v",
				document.File, document.Payload, row.Payload)
		}
		if !equalSets(document.Envelope, envelopeFields) {
			t.Errorf("%s: обязательные поля конверта %v, ожидались %v",
				document.File, document.Envelope, envelopeFields)
		}
	}
}

// TestServiceKnowsEveryIncomingEventType проверяет, что домен понимает типы событий схем.
func TestServiceKnowsEveryIncomingEventType(t *testing.T) {
	t.Parallel()

	for _, row := range contractTable {
		eventType := domain.EventType(row.EventType)
		if eventType == outbox.EventSent || eventType == outbox.EventFailed {
			// Обратные события сервис публикует сам, разбирать их ему не нужно.
			continue
		}

		if _, err := domain.ParseEventType(row.EventType); err != nil {
			t.Errorf("тип события %q из схемы %s не известен домену", row.EventType, row.File)
		}
	}
}

// TestContractFilenamesFollowVersioning проверяет правило версионирования схем.
func TestContractFilenamesFollowVersioning(t *testing.T) {
	t.Parallel()

	for _, row := range contractTable {
		if !slices.Contains([]string{".v1.json"}, row.File[len(row.File)-len(".v1.json"):]) {
			t.Errorf("файл %s не следует правилу имени «имя.v1.json»", row.File)
		}
	}
}

// TestTopologyMatchesLegacyLayout сверяет топологию брокера с раскладкой прежнего сервиса.
func TestTopologyMatchesLegacyLayout(t *testing.T) {
	t.Parallel()

	cfg := config.DefaultBrokerConfig()
	cfg.URL = "amqp://guest:guest@localhost:5672/"

	topology := amqp.BuildTopology(cfg)
	if len(topology.Exchanges) != 2 {
		t.Fatalf("обменов %d, ожидалось 2", len(topology.Exchanges))
	}

	exchanges := map[string]string{}
	for _, exchange := range topology.Exchanges {
		exchanges[exchange.Name] = exchange.Kind
		if !exchange.Durable {
			t.Errorf("обмен %s должен быть долговечным", exchange.Name)
		}
	}
	if exchanges[cfg.Exchange] != "topic" || exchanges[cfg.DeadLetterExchange] != "topic" {
		t.Fatalf("обмены = %v", exchanges)
	}

	queues := map[string]bool{}
	for _, queue := range topology.Queues {
		queues[queue.Name] = queue.Durable
	}
	if !queues[cfg.DeadLetterQueue] {
		t.Errorf("очереди отказов %s нет в топологии", cfg.DeadLetterQueue)
	}

	ordersQueue := cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup)
	contactsQueue := cfg.QueueName(cfg.ContactsStream, cfg.ContactsGroup)
	if !queues[ordersQueue] || !queues[contactsQueue] {
		t.Errorf("рабочие очереди не объявлены: %v", queues)
	}
	if cfg.OrdersGroup == cfg.ContactsGroup {
		t.Error("группы потребителей потоков должны различаться")
	}

	bindings := map[string]string{}
	for _, binding := range topology.Bindings {
		bindings[binding.Queue] = binding.Exchange + ":" + binding.RoutingKey
	}

	if got := bindings[cfg.DeadLetterQueue]; got != cfg.DeadLetterExchange+":#" {
		t.Errorf("привязка очереди отказов = %q", got)
	}
	if got := bindings[ordersQueue]; got != cfg.Exchange+":orders.#" {
		t.Errorf("привязка очереди заказов = %q", got)
	}
	if got := bindings[contactsQueue]; got != cfg.Exchange+":contacts.#" {
		t.Errorf("привязка очереди контактов = %q", got)
	}

	// Ключ маршрутизации — «домен + полный тип события».
	for eventType, want := range map[string]string{
		"order.created":        "orders.order.created",
		"user.contact_changed": "contacts.user.contact_changed",
		"notification.sent":    "notifications.notification.sent",
	} {
		key, ok := cfg.RoutingKey(eventType)
		if !ok || key != want {
			t.Errorf("ключ маршрутизации %q = %q (найден: %v), ожидался %q", eventType, key, ok, want)
		}
	}

	// Аргументы рабочих очередей: отказ уходит в обмен отказов, срок жизни задан.
	for _, queue := range topology.Queues {
		if queue.Name == cfg.DeadLetterQueue {
			continue
		}

		if queue.Arguments["x-dead-letter-exchange"] != cfg.DeadLetterExchange {
			t.Errorf("очередь %s: x-dead-letter-exchange = %v", queue.Name, queue.Arguments["x-dead-letter-exchange"])
		}
		if queue.Arguments["x-dead-letter-routing-key"] != queue.Name {
			t.Errorf("очередь %s: x-dead-letter-routing-key = %v", queue.Name, queue.Arguments["x-dead-letter-routing-key"])
		}
		if queue.Arguments["x-message-ttl"] == nil {
			t.Errorf("очередь %s: не задан срок жизни сообщения", queue.Name)
		}
	}
}
