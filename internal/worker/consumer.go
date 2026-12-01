// Package worker содержит фоновые процессы сервиса.
package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Значения по умолчанию, если настройка не задана.
const (
	defaultShutdownTimeout = 10 * time.Second
	defaultMaxAttempts     = 1
	defaultMaxInFlight     = 1
)

// Причины остановки потребителя.
const (
	// reasonSignal — получен сигнал остановки процесса.
	reasonSignal = "signal"
	// reasonClosed — брокер закрыл поток сообщений.
	reasonClosed = "closed"
)

// Options — настройки процесса обработки.
type Options struct {
	// ShutdownTimeout ограничивает ожидание начатых сообщений.
	ShutdownTimeout time.Duration
	// MaxAttempts — предел попыток обработки до отправки в обмен отказов.
	MaxAttempts int
	// MaxInFlight ограничивает число одновременных обработчиков.
	MaxInFlight int
	// Retry возвращает сообщение в очередь с увеличенным счётчиком попыток.
	// Без него сбой обработки возвращает сообщение через Nack(requeue=true).
	Retry ports.MessageRetry
}

// Consumer — процесс обработки событий с корректной остановкой.
//
// Приём идёт с ручным подтверждением: сообщение подтверждается только после
// успешной обработки, при сбое возвращается в очередь, а исчерпавшее попытки
// уходит в обмен отказов. По отмене контекста новые сообщения не берутся,
// начатые дожидаются решения.
type Consumer struct {
	opener          ports.SessionOpener
	logger          *slog.Logger
	shutdownTimeout time.Duration
	maxAttempts     int
	maxInFlight     int
	retry           ports.MessageRetry
}

// NewConsumer собирает процесс обработки событий.
func NewConsumer(opener ports.SessionOpener, logger *slog.Logger, options Options) *Consumer {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if options.ShutdownTimeout <= 0 {
		options.ShutdownTimeout = defaultShutdownTimeout
	}
	if options.MaxAttempts < 1 {
		options.MaxAttempts = defaultMaxAttempts
	}
	if options.MaxInFlight < 1 {
		options.MaxInFlight = defaultMaxInFlight
	}

	return &Consumer{
		opener:          opener,
		logger:          logger,
		shutdownTimeout: options.ShutdownTimeout,
		maxAttempts:     options.MaxAttempts,
		maxInFlight:     options.MaxInFlight,
		retry:           options.Retry,
	}
}

// Consume принимает сообщения до отмены контекста и возвращает итог.
func (c *Consumer) Consume(ctx context.Context, handler ports.MessageHandler) (ports.ConsumeResult, error) {
	stats := &ports.ConsumeResult{}
	var statsMu sync.Mutex

	session, err := c.opener.Open(ctx)
	if err != nil {
		return ports.ConsumeResult{}, err
	}
	defer func() {
		if closeErr := session.Close(); closeErr != nil {
			c.logger.Warn("Не удалось закрыть сессию брокера.",
				slog.String(observability.FieldErrorCode, "session-close"))
		}
	}()

	// Начатые сообщения доводятся до конца даже после сигнала остановки.
	handling := context.WithoutCancel(ctx)

	slots := make(chan struct{}, c.maxInFlight)
	var inFlight sync.WaitGroup

	merge := func(delta ports.ConsumeResult) {
		statsMu.Lock()
		defer statsMu.Unlock()

		stats.Received += delta.Received
		stats.Processed += delta.Processed
		stats.Skipped += delta.Skipped
		stats.Invalid += delta.Invalid
		stats.Returned += delta.Returned
		stats.DeadLettered += delta.DeadLettered
		stats.Failed += delta.Failed
	}

	for {
		select {
		case <-ctx.Done():
			c.stop(ctx, &inFlight, reasonSignal)
			return snapshot(stats, &statsMu), nil
		case slots <- struct{}{}:
		}

		select {
		case <-ctx.Done():
			<-slots
			c.stop(ctx, &inFlight, reasonSignal)
			return snapshot(stats, &statsMu), nil

		case message, ok := <-session.Deliveries():
			if !ok {
				// Поток закрыт: новые сообщения не придут.
				<-slots
				c.stop(ctx, &inFlight, reasonClosed)
				return snapshot(stats, &statsMu), nil
			}

			inFlight.Add(1)
			go func(message ports.Message) {
				defer inFlight.Done()
				defer func() { <-slots }()

				merge(c.handle(handling, handler, message))
			}(message)
		}
	}
}

// handle обрабатывает одно сообщение и выбирает подтверждение.
func (c *Consumer) handle(ctx context.Context, handler ports.MessageHandler, message ports.Message) ports.ConsumeResult {
	result := ports.ConsumeResult{Received: 1}

	err := handler(ctx, message)
	switch {
	case err == nil:
		return c.acknowledge(ctx, message, result, "processed")
	case errors.Is(err, ports.ErrInvalidMessage):
		return c.acknowledge(ctx, message, result, "invalid")
	case errors.Is(err, ports.ErrSkippedMessage):
		return c.acknowledge(ctx, message, result, "skipped")
	case message.Attempt() >= c.maxAttempts:
		return c.deadLetter(ctx, message, result)
	default:
		return c.returnToQueue(ctx, message, result)
	}
}

// acknowledge подтверждает сообщение и учитывает исход обработки.
func (c *Consumer) acknowledge(ctx context.Context, message ports.Message, result ports.ConsumeResult, outcome string) ports.ConsumeResult {
	if ackErr := message.Ack(); ackErr != nil {
		c.logger.WarnContext(ctx, "Сообщение не подтверждено.",
			slog.String(observability.FieldEventID, message.MessageID()),
			slog.String(observability.FieldRoutingKey, message.RoutingKey()),
			slog.String(observability.FieldErrorCode, "ack"))
		result.Failed++
		return result
	}

	switch outcome {
	case "invalid":
		result.Invalid++
	case "skipped":
		result.Skipped++
	default:
		result.Processed++
	}

	return result
}

// returnToQueue возвращает сообщение в очередь после сбоя обработки.
//
// Сообщение переопубликовывается с x-attempt+1 и подтверждается: обычный
// Nack(requeue=true) не увеличивает счётчик попыток, и предел не работал бы.
func (c *Consumer) returnToQueue(ctx context.Context, message ports.Message, result ports.ConsumeResult) ports.ConsumeResult {
	if c.retry != nil {
		// Заголовок x-attempt равен текущей попытке: следующая доставка
		// получит номер на единицу больше.
		if err := c.retry.Republish(ctx, message, message.Attempt()); err == nil {
			if ackErr := message.Ack(); ackErr == nil {
				result.Returned++
				c.logReturn(ctx, message)
				return result
			}
			// Оригинал останется неподтверждённым: копия защищена Inbox.
			c.logger.WarnContext(ctx, "Сообщение возвращено, но не подтверждено.",
				slog.String(observability.FieldEventID, message.MessageID()),
				slog.String(observability.FieldErrorCode, "ack"))
			result.Failed++
			return result
		}
	}

	if nackErr := message.Nack(true); nackErr != nil {
		c.logger.WarnContext(ctx, "Сообщение не возвращено в очередь.",
			slog.String(observability.FieldEventID, message.MessageID()),
			slog.String(observability.FieldRoutingKey, message.RoutingKey()),
			slog.String(observability.FieldErrorCode, "nack"))
		result.Failed++
		return result
	}

	result.Returned++
	c.logReturn(ctx, message)

	return result
}

// logReturn пишет причину повторной попытки техническими полями.
func (c *Consumer) logReturn(ctx context.Context, message ports.Message) {
	c.logger.WarnContext(ctx, "Событие не обработано; сообщение возвращено в очередь.",
		slog.String(observability.FieldEventID, message.MessageID()),
		slog.String(observability.FieldRoutingKey, message.RoutingKey()),
		slog.String(observability.FieldQueue, message.Queue()),
		slog.Int(observability.FieldAttempt, message.Attempt()),
		slog.String(observability.FieldErrorCode, "handler-failed"))
}

// deadLetter отправляет исчерпавшее попытки сообщение в обмен отказов.
func (c *Consumer) deadLetter(ctx context.Context, message ports.Message, result ports.ConsumeResult) ports.ConsumeResult {
	if nackErr := message.Nack(false); nackErr != nil {
		c.logger.WarnContext(ctx, "Сообщение не отправлено в обмен отказов.",
			slog.String(observability.FieldEventID, message.MessageID()),
			slog.String(observability.FieldRoutingKey, message.RoutingKey()),
			slog.String(observability.FieldErrorCode, "nack"))
		result.Failed++
		return result
	}

	result.DeadLettered++

	c.logger.WarnContext(ctx, "Сообщение отправлено в очередь отказов.",
		slog.String(observability.FieldEventID, message.MessageID()),
		slog.String(observability.FieldRoutingKey, message.RoutingKey()),
		slog.String(observability.FieldQueue, message.Queue()),
		slog.Int(observability.FieldAttempt, message.Attempt()),
		slog.String(observability.FieldErrorCode, "attempts-exhausted"))

	return result
}

// stop ждёт завершения начатых сообщений не дольше таймаута и пишет причину.
func (c *Consumer) stop(ctx context.Context, inFlight *sync.WaitGroup, reason string) {
	finished := make(chan struct{})
	go func() {
		inFlight.Wait()
		close(finished)
	}()

	timer := time.NewTimer(c.shutdownTimeout)
	defer timer.Stop()

	attrs := []any{
		slog.String(observability.FieldStatus, "stopped"),
		slog.String(observability.FieldErrorCode, reason),
	}

	select {
	case <-finished:
	case <-timer.C:
		// Ожидание не уложилось в таймаут: неподтверждённое сообщение вернёт брокер.
		attrs = []any{
			slog.String(observability.FieldStatus, "stopped"),
			slog.String(observability.FieldErrorCode, "shutdown-timeout"),
		}
	}

	c.logger.InfoContext(context.WithoutCancel(ctx), "Потребитель остановлен.", attrs...)
}

// snapshot копирует итог под защитой мьютекса.
func snapshot(stats *ports.ConsumeResult, mu *sync.Mutex) ports.ConsumeResult {
	mu.Lock()
	defer mu.Unlock()

	return *stats
}
