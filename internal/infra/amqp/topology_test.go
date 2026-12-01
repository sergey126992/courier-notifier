package amqp_test

import (
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/infra/amqp"
)

// testBrokerConfig — настройки брокера для проверок без сети.
func testBrokerConfig() config.BrokerConfig {
	return config.BrokerConfig{
		Heartbeat:          30 * time.Second,
		ConnectTimeout:     time.Second,
		PublishTimeout:     time.Second,
		Prefetch:           10,
		MessageTTL:         2 * time.Minute,
		MaxAttempts:        5,
		Exchange:           "events.test",
		DeadLetterExchange: "events.test.dlx",
		DeadLetterQueue:    "notifications.test.dlq",
		OrdersStream:       "events.test.orders",
		ContactsStream:     "events.test.contacts",
		OrdersGroup:        "group-orders",
		ContactsGroup:      "group-contacts",
		Routing:            map[string]string{"order": "orders", "user": "contacts"},
		ReconnectMin:       10 * time.Millisecond,
		ReconnectMax:       50 * time.Millisecond,
	}
}

func TestBuildTopology(t *testing.T) {
	t.Parallel()

	cfg := testBrokerConfig()
	spec := amqp.BuildTopology(cfg)

	if len(spec.Exchanges) != 2 {
		t.Fatalf("обменов = %d, ожидалось 2", len(spec.Exchanges))
	}
	for _, exchange := range spec.Exchanges {
		if exchange.Kind != "topic" || !exchange.Durable {
			t.Errorf("обмен %q должен быть topic и durable: %+v", exchange.Name, exchange)
		}
	}

	if len(spec.Queues) != 3 {
		t.Fatalf("очередей = %d, ожидалось 3", len(spec.Queues))
	}

	orders := cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup)
	found := map[string]bool{}
	for _, queue := range spec.Queues {
		found[queue.Name] = true
		if !queue.Durable {
			t.Errorf("очередь %q должна быть durable", queue.Name)
		}
		if queue.Name == cfg.DeadLetterQueue {
			if len(queue.Arguments) != 0 {
				t.Errorf("у очереди отказов не должно быть аргументов: %+v", queue.Arguments)
			}
			continue
		}
		if queue.Arguments["x-dead-letter-exchange"] != cfg.DeadLetterExchange {
			t.Errorf("очередь %q: обмен отказов = %v", queue.Name, queue.Arguments["x-dead-letter-exchange"])
		}
		if queue.Arguments["x-dead-letter-routing-key"] != queue.Name {
			t.Errorf("очередь %q: ключ возврата = %v", queue.Name, queue.Arguments["x-dead-letter-routing-key"])
		}
		if queue.Arguments["x-message-ttl"] != int64(120000) {
			t.Errorf("очередь %q: срок жизни = %v", queue.Name, queue.Arguments["x-message-ttl"])
		}
	}
	for _, name := range []string{cfg.DeadLetterQueue, orders, cfg.QueueName(cfg.ContactsStream, cfg.ContactsGroup)} {
		if !found[name] {
			t.Errorf("нет очереди %q", name)
		}
	}

	bindings := map[string]string{}
	for _, binding := range spec.Bindings {
		bindings[binding.Queue+"/"+binding.Exchange] = binding.RoutingKey
	}
	if bindings[cfg.DeadLetterQueue+"/"+cfg.DeadLetterExchange] != "#" {
		t.Errorf("очередь отказов привязана не «всё подряд»: %v", bindings)
	}
	if bindings[orders+"/"+cfg.Exchange] != "orders.#" {
		t.Errorf("очередь заказов привязана не по домену: %v", bindings)
	}
}
