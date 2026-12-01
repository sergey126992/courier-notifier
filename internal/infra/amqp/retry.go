package amqp

import (
	"context"
	"fmt"
	"sync"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Republisher возвращает сообщение в его очередь с увеличенным счётчиком попыток.
//
// Публикация идёт в обмен по умолчанию с ключом, равным имени очереди:
// сообщение возвращается именно туда, откуда пришло. Счётчик x-attempt
// растёт, поэтому предел попыток работает, в отличие от Nack(requeue=true).
type Republisher struct {
	cfg        config.BrokerConfig
	supervisor *Supervisor

	mu       sync.Mutex
	channel  *amqp091.Channel
	confirms <-chan amqp091.Confirmation
	returns  <-chan amqp091.Return
	closed   <-chan *amqp091.Error
}

// NewRepublisher создаёт возвращатель сообщений в очередь.
func NewRepublisher(cfg config.BrokerConfig, supervisor *Supervisor) *Republisher {
	return &Republisher{cfg: cfg, supervisor: supervisor}
}

// Republish публикует копию сообщения в его очередь и ждёт подтверждения.
//
// attempt — значение заголовка x-attempt: следующая доставка получит
// номер попытки на единицу больше.
func (r *Republisher) Republish(ctx context.Context, message ports.Message, attempt int) error {
	if attempt < 1 {
		attempt = 1
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if err := r.ensureChannel(ctx); err != nil {
		return err
	}

	headers := make(amqp091.Table, len(message.Headers())+1)
	for name, value := range message.Headers() {
		headers[name] = value
	}
	headers[attemptHeader] = int64(attempt)

	publishing := amqp091.Publishing{
		ContentType:  contentTypeJSON,
		DeliveryMode: amqp091.Persistent,
		MessageId:    message.MessageID(),
		Headers:      headers,
		Body:         message.Body(),
	}

	if err := r.channel.PublishWithContext(ctx, "", message.Queue(), true, false, publishing); err != nil {
		r.dropChannel()
		return fmt.Errorf("%w: повтор не опубликован", ports.ErrBrokerUnavailable)
	}

	timer := time.NewTimer(r.cfg.PublishTimeout)
	defer timer.Stop()

	returned := false

	for {
		select {
		case confirmation, ok := <-r.confirms:
			if !ok {
				r.dropChannel()
				return fmt.Errorf("%w: повтор не подтверждён", ports.ErrPublishUnconfirmed)
			}
			if !confirmation.Ack {
				r.dropChannel()
				return fmt.Errorf("%w: повтор отклонён", ports.ErrPublishNacked)
			}
			if returned {
				r.dropChannel()
				return fmt.Errorf("%w: очередь повтора не найдена", ports.ErrPublishNoRoute)
			}
			return nil

		case <-r.returns:
			returned = true

		case closeErr := <-r.closed:
			r.dropChannel()
			// Причина закрытия канала не меняет код возврата: наружу отдаётся общий.
			_ = closeErr
			return fmt.Errorf("%w: канал повтора закрыт", ports.ErrBrokerUnavailable)

		case <-ctx.Done():
			r.dropChannel()
			return ctx.Err()

		case <-timer.C:
			r.dropChannel()
			return fmt.Errorf("%w: повтор не подтверждён за %s", ports.ErrPublishUnconfirmed, r.cfg.PublishTimeout)
		}
	}
}

// ensureChannel открывает канал в режиме подтверждений.
func (r *Republisher) ensureChannel(ctx context.Context) error {
	if r.channel != nil && !r.channel.IsClosed() {
		return nil
	}
	r.dropChannel()

	channel, closed, err := r.supervisor.Channel(ctx)
	if err != nil {
		return err
	}
	if err := channel.Confirm(false); err != nil {
		_ = channel.Close()
		return fmt.Errorf("%w: канал повтора без подтверждений", ports.ErrBrokerUnavailable)
	}

	r.channel = channel
	r.confirms = channel.NotifyPublish(make(chan amqp091.Confirmation, 1))
	r.returns = channel.NotifyReturn(make(chan amqp091.Return, 1))
	r.closed = closed

	return nil
}

// dropChannel закрывает канал, чтобы следующая попытка подключилась заново.
func (r *Republisher) dropChannel() {
	if r.channel != nil {
		_ = r.channel.Close()
	}

	r.channel = nil
	r.confirms = nil
	r.returns = nil
	r.closed = nil
}
