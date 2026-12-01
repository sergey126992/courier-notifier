package amqp

import (
	"context"
	"errors"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/observability/metrics"
)

// errQueueMissing — очереди ещё нет: это не сбой источника, а пустое состояние.
var errQueueMissing = errors.New("очередь не объявлена")

// errBrokerMetrics — состояние очередей не прочитано.
var errBrokerMetrics = errors.New("состояние очередей не прочитано")

// notFoundCode — код отклика брокера «очередь не найдена».
const notFoundCode = 404

// Probe читает состояние рабочих очередей брокера.
//
// Опрос идёт отдельными каналами на общем соединении процесса; отставание
// считается по свойству времени самого старого сообщения, после чего
// сообщение возвращается в очередь.
type Probe struct {
	supervisor *Supervisor
	cfg        config.BrokerConfig
}

var _ metrics.Sources = (*Probe)(nil)

// NewProbe создаёт опросчик очередей.
func NewProbe(supervisor *Supervisor, cfg config.BrokerConfig) *Probe {
	return &Probe{supervisor: supervisor, cfg: cfg}
}

// DlqDepth не читается из брокера: глубина очереди отказов считается по базе.
func (p *Probe) DlqDepth(context.Context) ([]metrics.DlqDepthItem, error) {
	return nil, nil
}

// OldestUnpublished не читается из брокера: возраст Outbox считается по базе.
func (p *Probe) OldestUnpublished(context.Context) (time.Duration, error) {
	return 0, nil
}

// Queues читает число сообщений и отставание по каждой рабочей очереди.
func (p *Probe) Queues(ctx context.Context) ([]metrics.QueueStat, error) {
	names := p.queueNames()
	stats := make([]metrics.QueueStat, 0, len(names))

	for _, name := range names {
		pending, lag, err := p.inspect(ctx, name)
		if err != nil {
			return nil, err
		}

		stats = append(stats, metrics.QueueStat{Queue: name, Pending: pending, Lag: lag})
	}

	return stats, nil
}

// queueNames перечисляет рабочие очереди и очередь отказов из настроек.
func (p *Probe) queueNames() []string {
	streams := p.cfg.Streams()
	names := make([]string, 0, len(streams)+1)

	for _, stream := range streams {
		names = append(names, p.cfg.QueueName(stream.Name, stream.Group))
	}
	names = append(names, p.cfg.DeadLetterQueue)

	return names
}

// inspect читает состояние одной очереди: число сообщений и возраст головы.
func (p *Probe) inspect(ctx context.Context, name string) (int, time.Duration, error) {
	channel, _, err := p.supervisor.Channel(ctx)
	if err != nil {
		return 0, 0, errBrokerMetrics
	}
	defer func() {
		_ = channel.Close()
	}()

	queue, err := channel.QueueDeclarePassive(name, true, false, false, false, nil)
	if err != nil {
		if isNotFound(err) {
			return 0, 0, nil
		}

		p.supervisor.Reset()

		return 0, 0, errBrokerMetrics
	}

	lag, lagErr := lagOf(ctx, channel, name)
	if lagErr != nil && !errors.Is(lagErr, errQueueMissing) {
		return 0, 0, errBrokerMetrics
	}

	return queue.Messages, lag, nil
}

// lagOf читает время самого старого сообщения и возвращает его в очередь.
//
// Сообщение забирается без подтверждения и сразу возвращается: содержимое не
// читается и в журнал не попадает.
func lagOf(_ context.Context, channel *amqp091.Channel, name string) (time.Duration, error) {
	delivery, ok, err := channel.Get(name, false)
	if err != nil {
		if isNotFound(err) {
			return 0, errQueueMissing
		}

		return 0, errBrokerMetrics
	}
	if !ok {
		return 0, nil
	}

	defer func() {
		// Возврат в очередь: сообщение снова станет доступно потребителю.
		_ = delivery.Nack(false, true)
	}()

	if delivery.Timestamp.IsZero() {
		return 0, nil
	}

	lag := time.Since(delivery.Timestamp)
	if lag < 0 {
		return 0, nil
	}

	return lag, nil
}

// isNotFound сообщает, что брокер не нашёл очередь или обмен.
func isNotFound(err error) bool {
	var amqpErr *amqp091.Error
	if errors.As(err, &amqpErr) {
		return amqpErr.Code == notFoundCode
	}

	return false
}
