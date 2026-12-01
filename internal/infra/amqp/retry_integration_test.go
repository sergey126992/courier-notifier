package amqp_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/infra/amqp"
	"github.com/sergey126992/courier-notifier/internal/ports"
	"github.com/sergey126992/courier-notifier/internal/worker"
)

// errHandlerFailure — постоянный сбой обработчика в проверке повторов.
var errHandlerFailure = errors.New("сбой обработки")

// TestRetryRepublishIncrementsAttemptAndDeadLetters проверяет, что сбой
// обработки переопубликовывает сообщение с x-attempt+1, а по достижении
// предела сообщение уходит в очередь отказов, а не крутится в основной.
func TestRetryRepublishIncrementsAttemptAndDeadLetters(t *testing.T) {
	cfg := brokerConfig(t)
	cfg.MaxAttempts = 2
	declareTopology(t, cfg)

	logger := newTestLogger(t)
	supervisor := amqp.NewSupervisor(cfg, logger)

	queue := cfg.QueueName(cfg.OrdersStream, cfg.OrdersGroup)
	opener := amqp.NewOpener(cfg, supervisor, queue, logger)
	retry := amqp.NewRepublisher(cfg, supervisor)

	var (
		mu       sync.Mutex
		attempts []int
	)

	consumer := worker.NewConsumer(opener, logger, worker.Options{
		ShutdownTimeout: 3 * time.Second,
		MaxAttempts:     cfg.MaxAttempts,
		MaxInFlight:     cfg.Prefetch,
		Retry:           retry,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = consumer.Consume(ctx, func(_ context.Context, message ports.Message) error {
			mu.Lock()
			attempts = append(attempts, message.Attempt())
			mu.Unlock()
			return errHandlerFailure
		})
	}()

	publishCtx, publishCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer publishCancel()

	if err := newPublisher(cfg, nil).Publish(publishCtx, newEvent("order.created", "dddddddd-dddd-4ddd-8ddd-dddddddddddd")); err != nil {
		t.Fatalf("публикация: %v", err)
	}

	waitForPolling(t, "сообщение не попало в очередь отказов", func() bool {
		return queueDepth(t, rawChannel(t, cfg.URL), cfg.DeadLetterQueue) == 1
	})

	mu.Lock()
	got := append([]int(nil), attempts...)
	mu.Unlock()

	if len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("попытки обработки = %v, ожидалось [1 2]", got)
	}

	channel := rawChannel(t, cfg.URL)
	if depth := queueDepth(t, channel, queue); depth != 0 {
		t.Errorf("в основной очереди осталось сообщений: %d", depth)
	}

	delivery, ok, err := channel.Get(cfg.DeadLetterQueue, false)
	if err != nil || !ok {
		t.Fatalf("чтение очереди отказов: %v (ok=%v)", err, ok)
	}
	defer func() { _ = delivery.Nack(false, true) }()

	if value, ok := delivery.Headers["x-attempt"]; !ok || value != int64(1) {
		t.Errorf("x-attempt в очереди отказов = %v, ожидалось 1", value)
	}
	if _, ok := delivery.Headers["x-death"]; !ok {
		t.Error("у сообщения в очереди отказов нет отметки x-death")
	}

	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("потребитель не остановился")
	}
}
