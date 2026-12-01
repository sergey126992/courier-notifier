package amqp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// redriveHeader — счётчик возвратов сообщения из аварийной очереди.
const redriveHeader = "x-redriven"

// defaultRedriveLimit ограничивает один возврат, если предел не задан.
const defaultRedriveLimit = 50

// Redriver возвращает сообщения аварийной очереди в основной обмен.
//
// Отдельной модели разбора у аварийной очереди нет: сообщение возвращается
// в основной поток с исходным ключом маршрутизации и обнулённым счётчиком
// попыток. Число возвратов ограничено, чтобы очередь не стала циклом.
type Redriver struct {
	cfg        config.BrokerConfig
	supervisor *Supervisor
	logger     *slog.Logger
}

// NewRedriver создаёт редьюсер аварийной очереди.
func NewRedriver(cfg config.BrokerConfig, supervisor *Supervisor, logger *slog.Logger) *Redriver {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Redriver{cfg: cfg, supervisor: supervisor, logger: logger}
}

// Redrive возвращает до limit сообщений и возвращает их число.
func (r *Redriver) Redrive(ctx context.Context, limit int) (int, error) {
	if limit < 1 {
		limit = defaultRedriveLimit
	}

	channel, closed, err := r.supervisor.Channel(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = channel.Close() }()

	if err := declare(channel, BuildTopology(r.cfg)); err != nil {
		return 0, err
	}
	if err := channel.Confirm(false); err != nil {
		return 0, fmt.Errorf("%w: канал без подтверждений", ports.ErrBrokerUnavailable)
	}

	confirms := channel.NotifyPublish(make(chan amqp091.Confirmation, 1))
	returns := channel.NotifyReturn(make(chan amqp091.Return, 1))

	redriven := 0

	for redriven < limit {
		delivery, ok, getErr := channel.Get(r.cfg.DeadLetterQueue, false)
		if getErr != nil {
			return redriven, fmt.Errorf("%w: чтение аварийной очереди", ports.ErrBrokerUnavailable)
		}
		if !ok {
			break
		}

		redriveCount := headerInt(delivery.Headers, redriveHeader)
		if redriveCount >= r.cfg.MaxAttempts {
			// Предел возвратов исчерпан: сообщение остаётся в очереди для разбора.
			_ = delivery.Nack(false, true)
			break
		}

		headers := make(amqp091.Table, len(delivery.Headers)+1)
		for name, value := range delivery.Headers {
			headers[name] = value
		}
		headers[redriveHeader] = int64(redriveCount + 1)
		delete(headers, attemptHeader)

		publishing := amqp091.Publishing{
			ContentType:   contentTypeJSON,
			DeliveryMode:  amqp091.Persistent,
			MessageId:     delivery.MessageId,
			CorrelationId: delivery.CorrelationId,
			Timestamp:     delivery.Timestamp,
			Headers:       headers,
			Body:          delivery.Body,
		}

		if publishErr := channel.PublishWithContext(ctx, r.cfg.Exchange, r.routingKey(delivery), true, false, publishing); publishErr != nil {
			_ = delivery.Nack(false, true)
			return redriven, fmt.Errorf("%w: возврат не опубликован", ports.ErrBrokerUnavailable)
		}

		if waitErr := awaitRedrive(ctx, confirms, returns, closed, r.cfg.PublishTimeout); waitErr != nil {
			_ = delivery.Nack(false, true)
			return redriven, waitErr
		}

		if ackErr := delivery.Ack(false); ackErr != nil {
			return redriven, fmt.Errorf("%w: сообщение не подтверждено", ports.ErrBrokerUnavailable)
		}
		redriven++
	}

	if redriven > 0 {
		r.logger.InfoContext(ctx, "Сообщения возвращены из аварийной очереди.",
			slog.String(observability.FieldQueue, r.cfg.DeadLetterQueue),
			slog.Int(observability.FieldReturned, redriven))
	}

	return redriven, nil
}

// routingKey восстанавливает ключ публикации по типу события.
func (r *Redriver) routingKey(delivery amqp091.Delivery) string {
	var envelope struct {
		EventType string `json:"event_type"`
	}
	if err := json.Unmarshal(delivery.Body, &envelope); err == nil {
		if key, ok := r.cfg.RoutingKey(envelope.EventType); ok {
			return key
		}
	}
	return delivery.RoutingKey
}

// awaitRedrive ждёт подтверждения публикации и возврата сообщения без маршрута.
func awaitRedrive(ctx context.Context, confirms <-chan amqp091.Confirmation, returns <-chan amqp091.Return, closed <-chan *amqp091.Error, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	returned := false

	for {
		select {
		case confirmation, ok := <-confirms:
			if !ok {
				return fmt.Errorf("%w: подтверждение не получено", ports.ErrPublishUnconfirmed)
			}
			if !confirmation.Ack {
				return fmt.Errorf("%w: возврат отклонён", ports.ErrPublishNacked)
			}
			if returned {
				return fmt.Errorf("%w: сообщению некуда идти", ports.ErrPublishNoRoute)
			}
			return nil
		case <-returns:
			returned = true
		case closeErr := <-closed:
			// Причина закрытия канала не меняет код возврата: наружу отдаётся общий.
			_ = closeErr
			return fmt.Errorf("%w: канал закрыт", ports.ErrBrokerUnavailable)
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return fmt.Errorf("%w: подтверждение не получено за %s", ports.ErrPublishUnconfirmed, timeout)
		}
	}
}

// headerInt читает целое из заголовка сообщения.
func headerInt(headers amqp091.Table, name string) int {
	value, ok := asInt(headers[name])
	if !ok {
		return 0
	}
	return value
}
