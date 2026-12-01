package amqp_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/infra/amqp"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

func TestNames(t *testing.T) {
	t.Parallel()

	if got := amqp.NewCheck("amqp://localhost/").Name(); got != "broker" {
		t.Errorf("имя проверки = %q", got)
	}
	if got := newPublisher(testBrokerConfig(), nil).Name(); got != "publisher" {
		t.Errorf("имя проверки публикатора = %q", got)
	}
}

func TestCheckHidesBrokerURL(t *testing.T) {
	t.Parallel()

	// Порт 1 закрыт: соединение отклоняется сразу, сетевого ожидания нет.
	check := amqp.NewCheck("amqp://notifier:supersecret@127.0.0.1:1/")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	err := check.Check(ctx)
	if err == nil {
		t.Fatal("ожидалась ошибка соединения")
	}
	if strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("секрет попал в текст ошибки: %v", err)
	}
}

func TestDialRespectsExpiredContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := amqp.Dial(ctx, "amqp://127.0.0.1:1/"); err == nil {
		t.Fatal("ожидалась ошибка отменённого контекста")
	}
}

// TestDeclareAgainstRunningBroker проверяет настоящее объявление топологии
// только при поднятом брокере: без него тест пропускается и не висит.
func TestDeclareAgainstRunningBroker(t *testing.T) {
	if testing.Short() {
		t.Skip("в коротком режиме внешние зависимости не проверяются")
	}

	url := os.Getenv("NOTIFIER_TEST_RABBITMQ_URL")
	if url == "" {
		t.Skip("нет NOTIFIER_TEST_RABBITMQ_URL: брокер для проверки не поднят")
	}

	cfg := testBrokerConfig()
	cfg.URL = url

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Пустое описание проверяет только право сервиса открыть канал.
	if err := amqp.NewTopology(cfg).Declare(ctx, ports.Topology{}); err != nil {
		t.Fatalf("объявление топологии не прошло: %v", err)
	}
	if err := amqp.NewCheck(url).Check(ctx); err != nil {
		t.Fatalf("проверка брокера не прошла: %v", err)
	}
}

// TestSupervisorRetriesUnavailableBroker проверяет, что недоступный брокер
// не приводит к падению или зависанию: цикл повторных попыток завершается
// по отмене контекста и не раскрывает доступ.
func TestSupervisorRetriesUnavailableBroker(t *testing.T) {
	t.Parallel()

	cfg := testBrokerConfig()
	cfg.URL = "amqp://notifier:supersecret@127.0.0.1:1/"
	cfg.ConnectTimeout = 200 * time.Millisecond
	cfg.ReconnectMin = 10 * time.Millisecond
	cfg.ReconnectMax = 50 * time.Millisecond

	supervisor := amqp.NewSupervisor(cfg, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()

	_, _, err := supervisor.Channel(ctx)
	if err == nil {
		t.Fatal("ожидалась ошибка недоступного брокера")
	}
	if strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("секрет попал в текст ошибки: %v", err)
	}
}
