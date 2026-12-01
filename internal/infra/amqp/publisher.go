package amqp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// contentTypeJSON — тип содержимого сообщения.
const contentTypeJSON = "application/json"

// Publisher публикует события в обмен брокера.
//
// Публикация считается успешной только после подтверждения брокера.
// Сообщение без маршрута возвращается брокером и считается ошибкой.
// Публикации сериализуются на одном канале, чтобы подтверждения
// сопоставлялись с сообщениями однозначно.
type Publisher struct {
	cfg        config.BrokerConfig
	supervisor *Supervisor
	validator  ports.EnvelopeValidator
	logger     *slog.Logger

	mu       sync.Mutex
	channel  *amqp091.Channel
	confirms <-chan amqp091.Confirmation
	returns  <-chan amqp091.Return
	closed   <-chan *amqp091.Error
}

// NewPublisher создаёт публикатор.
//
// Проверка конверта по общей схеме выполняется до публикации; без
// проверяющего конверты публикатор не создаётся.
func NewPublisher(cfg config.BrokerConfig, supervisor *Supervisor, validator ports.EnvelopeValidator, logger *slog.Logger) *Publisher {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &Publisher{
		cfg:        cfg,
		supervisor: supervisor,
		validator:  validator,
		logger:     logger,
	}
}

// Name возвращает техническое имя проверки.
func (p *Publisher) Name() string {
	return "publisher"
}

// Check проверяет, что канал в режиме подтверждений открывается.
func (p *Publisher) Check(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.ensureChannel(ctx)
}

// Publish публикует событие и ждёт подтверждения брокера.
func (p *Publisher) Publish(ctx context.Context, event ports.Event) error {
	routingKey, ok := p.cfg.RoutingKey(event.EventType)
	if !ok {
		p.logFailure(event, "", "routing-unknown")
		return fmt.Errorf("%w: %s", ports.ErrRoutingUnknown, event.EventType)
	}

	if p.validator != nil {
		if err := p.validator.Validate(ctx, event.EventType, event.SchemaVersion, event.Body); err != nil {
			p.logFailure(event, routingKey, contractCode(err))
			return err
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if err := p.ensureChannel(ctx); err != nil {
		p.logFailure(event, routingKey, "broker-unavailable")
		return err
	}

	publishing := amqp091.Publishing{
		ContentType:   contentTypeJSON,
		DeliveryMode:  amqp091.Persistent,
		MessageId:     event.MessageID,
		CorrelationId: event.CorrelationID,
		Timestamp:     event.OccurredAt,
		Type:          event.EventType,
		Body:          event.Body,
	}

	err := p.channel.PublishWithContext(ctx, p.cfg.Exchange, routingKey, true, false, publishing)
	if err != nil {
		p.dropChannel()
		p.logFailure(event, routingKey, "broker-unavailable")
		return fmt.Errorf("%w: публикация не принята", ports.ErrBrokerUnavailable)
	}

	err = p.await(ctx, event, routingKey)
	if err != nil {
		p.logFailure(event, routingKey, publishCode(err))
	}

	return err
}

// await ждёт подтверждения публикации и возврата сообщения без маршрута.
//
// Возврат не завершает ожидание: брокер всё равно пришлёт подтверждение,
// иначе следующая публикация прочитала бы чужое подтверждение.
func (p *Publisher) await(ctx context.Context, event ports.Event, routingKey string) error {
	timer := time.NewTimer(p.cfg.PublishTimeout)
	defer timer.Stop()

	returned := false
	replyCode := 0

	for {
		select {
		case confirmation, ok := <-p.confirms:
			if !ok {
				p.dropChannel()
				return fmt.Errorf("%w: подтверждение не получено", ports.ErrPublishUnconfirmed)
			}
			if !confirmation.Ack {
				p.dropChannel()
				return fmt.Errorf("%w: отрицательное подтверждение", ports.ErrPublishNacked)
			}
			if returned {
				return fmt.Errorf("%w: код %d", ports.ErrPublishNoRoute, replyCode)
			}
			return nil

		case returnedMessage := <-p.returns:
			if !returned {
				returned = true
				replyCode = int(returnedMessage.ReplyCode)
			}

		case closeErr := <-p.closed:
			p.dropChannel()
			// Причина закрытия канала не меняет код возврата: наружу отдаётся общий.
			_ = closeErr
			return fmt.Errorf("%w: канал закрыт", ports.ErrPublishUnconfirmed)

		case <-ctx.Done():
			// Канал закрывается: иначе позднее подтверждение осталось бы
			// в очереди и следующая публикация приняла бы его за своё.
			p.dropChannel()
			return ctx.Err()

		case <-timer.C:
			p.dropChannel()
			return fmt.Errorf("%w: брокер не ответил за %s", ports.ErrPublishUnconfirmed, p.cfg.PublishTimeout)
		}
	}
}

// ensureChannel открывает канал в режиме подтверждений и объявляет обмены.
func (p *Publisher) ensureChannel(ctx context.Context) error {
	if p.channel != nil && !p.channel.IsClosed() {
		return nil
	}
	p.dropChannel()

	channel, closed, err := p.supervisor.Channel(ctx)
	if err != nil {
		return err
	}

	if err := channel.Confirm(false); err != nil {
		_ = channel.Close()
		return fmt.Errorf("%w: канал без подтверждений", ports.ErrBrokerUnavailable)
	}

	if err := declareExchanges(channel, p.cfg); err != nil {
		_ = channel.Close()
		return err
	}

	p.channel = channel
	p.confirms = channel.NotifyPublish(make(chan amqp091.Confirmation, 1))
	p.returns = channel.NotifyReturn(make(chan amqp091.Return, 1))
	p.closed = closed

	return nil
}

// dropChannel закрывает канал, чтобы следующая публикация подключилась заново.
func (p *Publisher) dropChannel() {
	if p.channel != nil {
		_ = p.channel.Close()
	}

	p.channel = nil
	p.confirms = nil
	p.returns = nil
	p.closed = nil
}

// logFailure пишет только идентификаторы, ключ маршрутизации и код причины:
// содержимое события в журнал не попадает.
func (p *Publisher) logFailure(event ports.Event, routingKey, code string) {
	p.logger.Warn("Публикация события не выполнена.",
		slog.String(observability.FieldEventID, event.MessageID),
		slog.String(observability.FieldRoutingKey, routingKey),
		slog.String(observability.FieldCorrelationID, event.CorrelationID),
		slog.String(observability.FieldErrorCode, code))
}

// contractCode выбирает код причины отказа проверки конверта.
func contractCode(err error) string {
	switch {
	case errors.Is(err, ports.ErrContractUnknown):
		return "contract-unknown"
	case errors.Is(err, ports.ErrContractInvalid):
		return "contract-invalid"
	default:
		return "contract-error"
	}
}

// publishCode выбирает код причины неудачной публикации.
func publishCode(err error) string {
	switch {
	case errors.Is(err, ports.ErrPublishNoRoute):
		return "no-route"
	case errors.Is(err, ports.ErrPublishNacked):
		return "nacked"
	case errors.Is(err, ports.ErrPublishUnconfirmed):
		return "unconfirmed"
	case errors.Is(err, ports.ErrBrokerUnavailable):
		return "broker-unavailable"
	default:
		return "publish-failed"
	}
}
