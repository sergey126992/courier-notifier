package amqp

import (
	"context"
	"errors"
	"fmt"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// exchangeKindTopic — тип обмена «по теме»: ключ маршрутизации сопоставляется
// с шаблонами привязок.
const exchangeKindTopic = "topic"

// Topology объявляет топологию брокера.
type Topology struct {
	cfg config.BrokerConfig
}

// NewTopology создаёт объявитель топологии.
func NewTopology(cfg config.BrokerConfig) *Topology {
	return &Topology{cfg: cfg}
}

// Declare открывает канал и объявляет переданные обмены, очереди и привязки.
//
// Объявление идемпотентно: повторный запуск безопасен, но расхождение
// аргументов даёт ошибку с именем элемента.
func (t *Topology) Declare(ctx context.Context, spec ports.Topology) error {
	conn, err := dial(ctx, t.cfg)
	if err != nil {
		return err
	}
	defer func() {
		_ = conn.Close()
	}()

	channel, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("%w: канал не открыт", ports.ErrBrokerUnavailable)
	}
	defer func() {
		_ = channel.Close()
	}()

	return declare(channel, spec)
}

// BuildTopology строит описание топологии из настроек брокера.
//
// Один обмен событий, обмен отказов, очередь отказов с привязкой «всё подряд»
// и по одной рабочей очереди на поток.
func BuildTopology(cfg config.BrokerConfig) ports.Topology {
	streams := cfg.Streams()

	queues := make([]ports.Queue, 0, len(streams)+1)
	queues = append(queues, ports.Queue{Name: cfg.DeadLetterQueue, Durable: true})

	bindings := make([]ports.Binding, 0, len(streams)+1)
	bindings = append(bindings, ports.Binding{
		Queue:      cfg.DeadLetterQueue,
		Exchange:   cfg.DeadLetterExchange,
		RoutingKey: cfg.DeadLetterBinding(),
	})

	for _, stream := range streams {
		queue := cfg.QueueName(stream.Name, stream.Group)
		queues = append(queues, ports.Queue{
			Name:      queue,
			Durable:   true,
			Arguments: cfg.QueueArguments(queue),
		})

		pattern, ok := cfg.BindingPattern(stream.Name)
		if !ok {
			continue
		}
		bindings = append(bindings, ports.Binding{
			Queue:      queue,
			Exchange:   cfg.Exchange,
			RoutingKey: pattern,
		})
	}

	return ports.Topology{
		Exchanges: []ports.Exchange{
			{Name: cfg.Exchange, Kind: exchangeKindTopic, Durable: true},
			{Name: cfg.DeadLetterExchange, Kind: exchangeKindTopic, Durable: true},
		},
		Queues:   queues,
		Bindings: bindings,
	}
}

// declare объявляет элементы топологии по порядку.
func declare(channel *amqp091.Channel, spec ports.Topology) error {
	for _, exchange := range spec.Exchanges {
		if err := channel.ExchangeDeclare(exchange.Name, exchange.Kind, exchange.Durable, false, false, false, nil); err != nil {
			return elementError("обмен", exchange.Name, err)
		}
	}

	for _, queue := range spec.Queues {
		if _, err := channel.QueueDeclare(queue.Name, queue.Durable, false, false, false, queue.Arguments); err != nil {
			return elementError("очередь", queue.Name, err)
		}
	}

	for _, binding := range spec.Bindings {
		if err := channel.QueueBind(binding.Queue, binding.RoutingKey, binding.Exchange, false, nil); err != nil {
			return elementError("привязку очереди", binding.Queue, err)
		}
	}

	return nil
}

// declareExchanges объявляет обмены событий и отказов.
func declareExchanges(channel *amqp091.Channel, cfg config.BrokerConfig) error {
	return declare(channel, ports.Topology{Exchanges: BuildTopology(cfg).Exchanges})
}

// elementError называет элемент топологии и код причины брокера.
func elementError(kind, name string, err error) error {
	return fmt.Errorf("не удалось объявить %s %q: %s", kind, name, brokerReason(err))
}

// brokerReason переводит ошибку брокера в безопасный текст: код причины и
// пояснение сервера без адреса и доступа.
func brokerReason(err error) string {
	var amqpErr *amqp091.Error
	if errors.As(err, &amqpErr) {
		return fmt.Sprintf("код %d: %s", amqpErr.Code, amqpErr.Reason)
	}
	return "ошибка канала брокера"
}
