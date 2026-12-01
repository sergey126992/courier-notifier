package worker_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
	"github.com/sergey126992/courier-notifier/internal/worker"
)

// fakeOpener открывает подставную сессию брокера.
type fakeOpener struct {
	session *fakeSession
	err     error
}

func (o fakeOpener) Open(context.Context) (ports.Session, error) {
	if o.err != nil {
		return nil, o.err
	}
	return o.session, nil
}

// fakeSession — подставное соединение и канал.
type fakeSession struct {
	deliveries chan ports.Message
	closed     atomic.Bool
	closeErr   error
}

func newFakeSession() *fakeSession {
	return &fakeSession{deliveries: make(chan ports.Message, 8)}
}

func (s *fakeSession) Deliveries() <-chan ports.Message { return s.deliveries }

func (s *fakeSession) Close() error {
	s.closed.Store(true)
	return s.closeErr
}

// fakeMessage — подставное сообщение с записью решения потребителя.
type fakeMessage struct {
	id      string
	attempt int
	queue   string

	acked   atomic.Bool
	nacked  atomic.Bool
	requeue atomic.Bool

	ackErr  error
	nackErr error

	once sync.Once
	done chan struct{}
}

func newFakeMessage(id string, attempt int) *fakeMessage {
	return &fakeMessage{id: id, attempt: attempt, queue: "queue", done: make(chan struct{})}
}

func (m *fakeMessage) MessageID() string       { return m.id }
func (m *fakeMessage) RoutingKey() string      { return "orders.order.created" }
func (m *fakeMessage) Queue() string           { return m.queue }
func (m *fakeMessage) Body() []byte            { return []byte("{}") }
func (m *fakeMessage) Headers() map[string]any { return nil }
func (m *fakeMessage) Attempt() int            { return m.attempt }
func (m *fakeMessage) Redelivered() bool       { return false }

func (m *fakeMessage) Ack() error {
	m.acked.Store(true)
	m.once.Do(func() { close(m.done) })
	return m.ackErr
}

func (m *fakeMessage) Nack(requeue bool) error {
	m.nacked.Store(true)
	m.requeue.Store(requeue)
	m.once.Do(func() { close(m.done) })
	return m.nackErr
}

// newLogger собирает журнал в буфер, сохраняя белый список полей.
func newLogger() (*slog.Logger, *bytes.Buffer) {
	buffer := &bytes.Buffer{}
	return observability.NewLogger(buffer, slog.LevelDebug), buffer
}

// waitDone ждёт завершения потребителя с явной границей ожидания.
func waitDone(t *testing.T, done <-chan error) error {
	t.Helper()

	select {
	case err := <-done:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("потребитель не остановился вовремя")
		return nil
	}
}

// waitSignal ждёт события с явной границей ожидания.
func waitSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()

	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatal("событие не наступило вовремя")
	}
}

// stopEntries возвращает записи об остановке потребителя.
func stopEntries(t *testing.T, buffer *bytes.Buffer) []map[string]any {
	t.Helper()

	entries := make([]map[string]any, 0)

	for _, line := range strings.Split(strings.TrimSpace(buffer.String()), "\n") {
		if line == "" {
			continue
		}

		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("запись журнала не является JSON: %v (%s)", err, line)
		}
		if entry["msg"] == "Потребитель остановлен." {
			entries = append(entries, entry)
		}
	}

	return entries
}

// runConsumer запускает приём в отдельной горутине.
func runConsumer(ctx context.Context, consumer *worker.Consumer, handler ports.MessageHandler) chan error {
	done := make(chan error, 1)
	go func() {
		_, err := consumer.Consume(ctx, handler)
		done <- err
	}()
	return done
}

func TestConsumeWaitsForInFlightOnSignal(t *testing.T) {
	t.Parallel()

	session := newFakeSession()
	logger, buffer := newLogger()

	started := make(chan struct{})
	release := make(chan struct{})

	consumer := worker.NewConsumer(fakeOpener{session: session}, logger, worker.Options{ShutdownTimeout: time.Second})

	ctx, cancel := context.WithCancel(context.Background())
	done := runConsumer(ctx, consumer, func(context.Context, ports.Message) error {
		close(started)
		<-release
		return nil
	})

	message := newFakeMessage("event-1", 1)
	session.deliveries <- message
	waitSignal(t, started)

	cancel()

	select {
	case err := <-done:
		t.Fatalf("потребитель завершился до обработки сообщения: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	close(release)

	if err := waitDone(t, done); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if !session.closed.Load() {
		t.Error("сессия брокера не закрыта")
	}
	if !message.acked.Load() {
		t.Error("сообщение должно быть подтверждено после обработки")
	}

	entries := stopEntries(t, buffer)
	if len(entries) != 1 {
		t.Fatalf("записей об остановке = %d, ожидалась одна", len(entries))
	}
	if entries[0]["error_code"] != "signal" {
		t.Errorf("причина остановки = %v", entries[0]["error_code"])
	}
}

func TestConsumeAcksAfterSuccess(t *testing.T) {
	t.Parallel()

	session := newFakeSession()
	logger, _ := newLogger()

	consumer := worker.NewConsumer(fakeOpener{session: session}, logger, worker.Options{MaxAttempts: 3})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := runConsumer(ctx, consumer, func(context.Context, ports.Message) error { return nil })

	message := newFakeMessage("event-1", 1)
	session.deliveries <- message
	waitSignal(t, message.done)

	if !message.acked.Load() || message.nacked.Load() {
		t.Errorf("сообщение должно быть подтверждено: ack=%v nack=%v", message.acked.Load(), message.nacked.Load())
	}

	cancel()
	if err := waitDone(t, done); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
}

func TestConsumeReturnsMessageOnHandlerError(t *testing.T) {
	t.Parallel()

	session := newFakeSession()
	logger, _ := newLogger()

	consumer := worker.NewConsumer(fakeOpener{session: session}, logger, worker.Options{MaxAttempts: 3})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := runConsumer(ctx, consumer, func(context.Context, ports.Message) error {
		return errors.New("обработчик недоступен")
	})

	message := newFakeMessage("event-1", 1)
	session.deliveries <- message
	waitSignal(t, message.done)

	if !message.nacked.Load() || !message.requeue.Load() {
		t.Errorf("сообщение должно быть возвращено в очередь: nack=%v requeue=%v", message.nacked.Load(), message.requeue.Load())
	}

	cancel()
	if err := waitDone(t, done); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
}

func TestConsumeDeadLettersWhenAttemptsExhausted(t *testing.T) {
	t.Parallel()

	session := newFakeSession()
	logger, _ := newLogger()

	consumer := worker.NewConsumer(fakeOpener{session: session}, logger, worker.Options{MaxAttempts: 3})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := runConsumer(ctx, consumer, func(context.Context, ports.Message) error {
		return errors.New("постоянный сбой")
	})

	message := newFakeMessage("event-1", 3)
	session.deliveries <- message
	waitSignal(t, message.done)

	if !message.nacked.Load() || message.requeue.Load() {
		t.Errorf("сообщение должно уйти в обмен отказов: nack=%v requeue=%v", message.nacked.Load(), message.requeue.Load())
	}

	cancel()
	if err := waitDone(t, done); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
}

func TestConsumeLimitsParallelHandlers(t *testing.T) {
	t.Parallel()

	session := newFakeSession()
	logger, _ := newLogger()

	const limit = 2

	consumer := worker.NewConsumer(fakeOpener{session: session}, logger, worker.Options{MaxInFlight: limit})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	release := make(chan struct{})
	var current, peak atomic.Int32

	done := runConsumer(ctx, consumer, func(context.Context, ports.Message) error {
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

	messages := make([]*fakeMessage, 0, 5)
	for index := 0; index < 5; index++ {
		message := newFakeMessage("event", 1)
		messages = append(messages, message)
		session.deliveries <- message
	}

	if err := waitFor(t, func() bool { return current.Load() == limit }); err != nil {
		t.Fatalf("обработчики не заполнили пул: %v", err)
	}

	if got := peak.Load(); got > limit {
		t.Fatalf("одновременных обработчиков = %d, предел %d", got, limit)
	}

	close(release)

	for _, message := range messages {
		waitSignal(t, message.done)
	}

	cancel()
	if err := waitDone(t, done); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
}

func TestConsumeStopsByShutdownTimeout(t *testing.T) {
	t.Parallel()

	session := newFakeSession()
	logger, buffer := newLogger()

	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)

	consumer := worker.NewConsumer(fakeOpener{session: session}, logger, worker.Options{ShutdownTimeout: 20 * time.Millisecond})

	ctx, cancel := context.WithCancel(context.Background())
	done := runConsumer(ctx, consumer, func(context.Context, ports.Message) error {
		close(started)
		<-release
		return nil
	})

	session.deliveries <- newFakeMessage("event-1", 1)
	waitSignal(t, started)

	beginning := time.Now()
	cancel()

	if err := waitDone(t, done); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if elapsed := time.Since(beginning); elapsed > time.Second {
		t.Fatalf("остановка заняла %s, ожидался таймаут", elapsed)
	}
	if !session.closed.Load() {
		t.Error("сессия брокера не закрыта")
	}

	entries := stopEntries(t, buffer)
	if len(entries) != 1 || entries[0]["error_code"] != "shutdown-timeout" {
		t.Fatalf("записи об остановке: %+v", entries)
	}
}

func TestConsumeStopsWhenDeliveriesClosed(t *testing.T) {
	t.Parallel()

	session := newFakeSession()
	logger, buffer := newLogger()

	consumer := worker.NewConsumer(fakeOpener{session: session}, logger, worker.Options{})

	done := runConsumer(context.Background(), consumer, func(context.Context, ports.Message) error { return nil })

	close(session.deliveries)

	if err := waitDone(t, done); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if !session.closed.Load() {
		t.Error("сессия брокера не закрыта")
	}

	entries := stopEntries(t, buffer)
	if len(entries) != 1 || entries[0]["error_code"] != "closed" {
		t.Fatalf("записи об остановке: %+v", entries)
	}
}

func TestConsumeReturnsOpenError(t *testing.T) {
	t.Parallel()

	logger, _ := newLogger()
	consumer := worker.NewConsumer(fakeOpener{err: errors.New("брокер недоступен")}, logger, worker.Options{})

	if _, err := consumer.Consume(context.Background(), func(context.Context, ports.Message) error { return nil }); err == nil {
		t.Fatal("ожидалась ошибка открытия сессии")
	}
}

// waitFor ждёт выполнения условия с явной границей ожидания.
func waitFor(t *testing.T, condition func() bool) error {
	t.Helper()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}

	return errors.New("условие не выполнено вовремя")
}

// fakeRetry запоминает повторную публикацию сообщения.
type fakeRetry struct {
	mu      sync.Mutex
	calls   int
	attempt int
	err     error
}

func (r *fakeRetry) Republish(_ context.Context, _ ports.Message, attempt int) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.calls++
	r.attempt = attempt

	return r.err
}

func (r *fakeRetry) state() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.calls, r.attempt
}

func TestConsumeAcknowledgesInvalidAndSkipped(t *testing.T) {
	t.Parallel()

	session := newFakeSession()
	logger, _ := newLogger()

	consumer := worker.NewConsumer(fakeOpener{session: session}, logger, worker.Options{MaxAttempts: 3})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = consumer.Consume(ctx, func(context.Context, ports.Message) error {
			return ports.ErrInvalidMessage
		})
	}()

	invalid := newFakeMessage("event-1", 1)
	session.deliveries <- invalid
	waitSignal(t, invalid.done)

	if !invalid.acked.Load() || invalid.nacked.Load() {
		t.Errorf("невалидное сообщение должно быть подтверждено: ack=%v nack=%v", invalid.acked.Load(), invalid.nacked.Load())
	}

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("потребитель не остановился")
	}
}

func TestConsumeCountsInvalidAndSkipped(t *testing.T) {
	t.Parallel()

	session := newFakeSession()
	logger, _ := newLogger()

	consumer := worker.NewConsumer(fakeOpener{session: session}, logger, worker.Options{MaxAttempts: 3})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var calls atomic.Int32

	result := make(chan ports.ConsumeResult, 1)
	go func() {
		value, _ := consumer.Consume(ctx, func(context.Context, ports.Message) error {
			if calls.Add(1) == 1 {
				return ports.ErrInvalidMessage
			}
			return ports.ErrSkippedMessage
		})
		result <- value
	}()

	first := newFakeMessage("event-1", 1)
	session.deliveries <- first
	waitSignal(t, first.done)

	second := newFakeMessage("event-2", 1)
	session.deliveries <- second
	waitSignal(t, second.done)

	cancel()

	select {
	case value := <-result:
		if value.Invalid != 1 || value.Skipped != 1 || value.Processed != 0 {
			t.Errorf("итог = %+v, ожидалось 1 invalid и 1 skipped", value)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("потребитель не остановился")
	}
}

func TestConsumeRepublishesWithNextAttempt(t *testing.T) {
	t.Parallel()

	session := newFakeSession()
	logger, _ := newLogger()
	retry := &fakeRetry{}

	consumer := worker.NewConsumer(fakeOpener{session: session}, logger, worker.Options{MaxAttempts: 3, Retry: retry})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := runConsumer(ctx, consumer, func(context.Context, ports.Message) error {
		return errors.New("короткий сбой")
	})

	message := newFakeMessage("event-1", 1)
	session.deliveries <- message
	waitSignal(t, message.done)

	calls, attempt := retry.state()
	if calls != 1 || attempt != 1 {
		t.Fatalf("повторная публикация: вызовов %d, x-attempt %d; ожидалось 1 и 1", calls, attempt)
	}
	if !message.acked.Load() || message.nacked.Load() {
		t.Errorf("оригинал должен быть подтверждён: ack=%v nack=%v", message.acked.Load(), message.nacked.Load())
	}

	cancel()
	if err := waitDone(t, done); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
}

func TestConsumeRequeuesWhenRepublishFails(t *testing.T) {
	t.Parallel()

	session := newFakeSession()
	logger, _ := newLogger()
	retry := &fakeRetry{err: errors.New("нет канала")}

	consumer := worker.NewConsumer(fakeOpener{session: session}, logger, worker.Options{MaxAttempts: 3, Retry: retry})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := runConsumer(ctx, consumer, func(context.Context, ports.Message) error {
		return errors.New("короткий сбой")
	})

	message := newFakeMessage("event-1", 1)
	session.deliveries <- message
	waitSignal(t, message.done)

	if !message.nacked.Load() || !message.requeue.Load() {
		t.Errorf("сообщение должно остаться в очереди: nack=%v requeue=%v", message.nacked.Load(), message.requeue.Load())
	}

	cancel()
	if err := waitDone(t, done); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
}
