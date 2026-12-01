package config_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/config"
)

func TestBrokerDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(lookupFrom(requiredEnv()))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	broker := cfg.Broker
	if broker.Heartbeat != 30*time.Second || broker.ConnectTimeout != 5*time.Second {
		t.Errorf("таймауты брокера: %+v", broker)
	}
	if broker.Prefetch != 50 || broker.MaxAttempts != 5 {
		t.Errorf("prefetch/попытки: %d/%d", broker.Prefetch, broker.MaxAttempts)
	}
	if broker.MessageTTL != 5*time.Minute || broker.MessageTTLMilliseconds() != 300000 {
		t.Errorf("срок жизни сообщения: %s", broker.MessageTTL)
	}
	if broker.Exchange != "events" || broker.DeadLetterExchange != "events.dlx" || broker.DeadLetterQueue != "notifications.dlq" {
		t.Errorf("имена топологии: %+v", broker)
	}
	if broker.Vhost != "/" {
		t.Errorf("виртуальный хост = %q", broker.Vhost)
	}
	if got, want := broker.OrdersQueue(), "events.orders.notifier"; got != want {
		t.Errorf("очередь заказов = %q, ожидалось %q", got, want)
	}
	if got, want := broker.ContactsQueue(), "events.contacts.notifier-contacts"; got != want {
		t.Errorf("очередь контактов = %q, ожидалось %q", got, want)
	}
	if broker.OrdersQueue() == broker.ContactsQueue() {
		t.Error("потоки должны иметь разные очереди")
	}
}

func TestBrokerCustomValues(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvBrokerHeartbeat] = "15s"
	values[config.EnvBrokerConnectTimeout] = "3s"
	values[config.EnvBrokerPublishTimeout] = "4s"
	values[config.EnvBrokerPrefetch] = "7"
	values[config.EnvBrokerMessageTTL] = "2m"
	values[config.EnvBrokerMaxAttempts] = "9"
	values[config.EnvBrokerExchange] = "orders.events"
	values[config.EnvBrokerDLXExchange] = "orders.dlx"
	values[config.EnvBrokerDLQQueue] = "orders.dlq"
	values[config.EnvBrokerOrdersStream] = "flow.orders"
	values[config.EnvBrokerContactsStream] = "flow.contacts"
	values[config.EnvBrokerOrdersGroup] = "group-a"
	values[config.EnvBrokerContactsGroup] = "group-b"
	values[config.EnvBrokerRouting] = "order=orders,user=contacts"
	values[config.EnvBrokerReconnectMin] = "100ms"
	values[config.EnvBrokerReconnectMax] = "5s"
	values[config.EnvBrokerVhost] = "notifier"

	cfg, err := config.Load(lookupFrom(values))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	broker := cfg.Broker
	if broker.Exchange != "orders.events" || broker.DeadLetterExchange != "orders.dlx" || broker.DeadLetterQueue != "orders.dlq" {
		t.Errorf("имена топологии не прочитаны: %+v", broker)
	}
	if got, want := broker.OrdersQueue(), "flow.orders.group-a"; got != want {
		t.Errorf("очередь заказов = %q, ожидалось %q", got, want)
	}
	if got, want := broker.ContactsQueue(), "flow.contacts.group-b"; got != want {
		t.Errorf("очередь контактов = %q, ожидалось %q", got, want)
	}
	if broker.Prefetch != 7 || broker.MaxAttempts != 9 || broker.MessageTTL != 2*time.Minute {
		t.Errorf("числовые настройки: %+v", broker)
	}
	if broker.ReconnectMin != 100*time.Millisecond || broker.ReconnectMax != 5*time.Second {
		t.Errorf("паузы переподключения: %+v", broker)
	}
	if broker.Vhost != "notifier" {
		t.Errorf("виртуальный хост = %q", broker.Vhost)
	}
	if !strings.HasSuffix(broker.URL, "/notifier") {
		t.Errorf("виртуальный хост не попал в адрес брокера: %q", broker.URL)
	}
	if strings.Contains(broker.URL, "supersecret") {
		t.Error("адрес брокера не должен содержать секрет в отчёте")
	}
}

func TestBrokerRoutingAndNaming(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(lookupFrom(requiredEnv()))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	broker := cfg.Broker

	cases := []struct {
		eventType string
		want      string
	}{
		{"order.created", "orders.order.created"},
		{"order.delivered", "orders.order.delivered"},
		{"courier.assigned", "orders.courier.assigned"},
		{"user.contact_changed", "contacts.user.contact_changed"},
		{"notification.sent", "notifications.notification.sent"},
	}
	for _, testCase := range cases {
		got, ok := broker.RoutingKey(testCase.eventType)
		if !ok || got != testCase.want {
			t.Errorf("ключ маршрутизации %q = %q (%v), ожидалось %q", testCase.eventType, got, ok, testCase.want)
		}
	}

	for _, eventType := range []string{"unknown.event", "", "order"} {
		if key, ok := broker.RoutingKey(eventType); ok {
			t.Errorf("для типа %q ожидалась ошибка маршрутизации, получен ключ %q", eventType, key)
		}
	}

	bindings := map[string]string{
		broker.OrdersStream:   "orders.#",
		broker.ContactsStream: "contacts.#",
	}
	for stream, want := range bindings {
		got, ok := broker.BindingPattern(stream)
		if !ok || got != want {
			t.Errorf("шаблон привязки %q = %q (%v), ожидалось %q", stream, got, ok, want)
		}
	}
	if _, ok := broker.BindingPattern("events"); ok {
		t.Error("поток без домена не должен давать шаблон привязки")
	}
	if got := broker.DeadLetterBinding(); got != "#" {
		t.Errorf("шаблон привязки очереди отказов = %q", got)
	}

	arguments := broker.QueueArguments(broker.OrdersQueue())
	if arguments["x-dead-letter-exchange"] != broker.DeadLetterExchange {
		t.Errorf("аргумент обмена отказов = %v", arguments["x-dead-letter-exchange"])
	}
	if arguments["x-dead-letter-routing-key"] != broker.OrdersQueue() {
		t.Errorf("аргумент ключа возврата = %v", arguments["x-dead-letter-routing-key"])
	}
	if arguments["x-message-ttl"] != int64(300000) {
		t.Errorf("аргумент срока жизни = %v", arguments["x-message-ttl"])
	}
}

func TestBrokerVhostFromURL(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvBrokerURL] = "amqp://notifier:notifier@localhost:5673/tenant"

	cfg, err := config.Load(lookupFrom(values))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if cfg.Broker.Vhost != "tenant" {
		t.Errorf("виртуальный хост = %q, ожидался tenant", cfg.Broker.Vhost)
	}
}

func TestBrokerValidation(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		values map[string]string
		want   string
	}{
		{"пустое имя обмена", map[string]string{config.EnvBrokerExchange: "  "}, config.EnvBrokerExchange},
		{"пустое имя очереди", map[string]string{config.EnvBrokerDLQQueue: " "}, config.EnvBrokerDLQQueue},
		{"нулевой срок жизни", map[string]string{config.EnvBrokerMessageTTL: "0s"}, config.EnvBrokerMessageTTL},
		{"нулевой предел попыток", map[string]string{config.EnvBrokerMaxAttempts: "0"}, config.EnvBrokerMaxAttempts},
		{"нулевой prefetch", map[string]string{config.EnvBrokerPrefetch: "0"}, config.EnvBrokerPrefetch},
		{"пустая таблица маршрутизации", map[string]string{config.EnvBrokerRouting: ""}, config.EnvBrokerRouting},
		{"неверная таблица маршрутизации", map[string]string{config.EnvBrokerRouting: "order-orders"}, config.EnvBrokerRouting},
		{"паузы в обратном порядке", map[string]string{
			config.EnvBrokerReconnectMin: "10s",
			config.EnvBrokerReconnectMax: "1s",
		}, config.EnvBrokerReconnectMax},
		{"поток без домена", map[string]string{config.EnvBrokerOrdersStream: "orders"}, config.EnvBrokerOrdersStream},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			values := requiredEnv()
			for name, value := range testCase.values {
				values[name] = value
			}

			_, err := config.Load(lookupFrom(values))
			if err == nil {
				t.Fatal("ожидалась ошибка конфигурации")
			}
			var validation *config.ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("ожидалась ValidationError: %T", err)
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Errorf("ошибка не называет %s: %v", testCase.want, err)
			}
		})
	}
}
