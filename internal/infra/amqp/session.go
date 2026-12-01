package amqp

import (
	"context"
	"log/slog"
	"sync"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Opener открывает сессию приёма сообщений одной очереди.
type Opener struct {
	cfg        config.BrokerConfig
	supervisor *Supervisor
	queue      string
	logger     *slog.Logger
}

// NewOpener создаёт открыватель сессии для указанной очереди.
func NewOpener(cfg config.BrokerConfig, supervisor *Supervisor, queue string, logger *slog.Logger) *Opener {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Opener{cfg: cfg, supervisor: supervisor, queue: queue, logger: logger}
}

// Open запускает цикл приёма и сразу возвращает сессию.
//
// Открытие не ждёт брокера: недоступный брокер лишь приостанавливает приём,
// а процесс продолжает работать и ждёт восстановления связи.
func (o *Opener) Open(ctx context.Context) (ports.Session, error) {
	runCtx, cancel := context.WithCancel(ctx)

	session := &session{
		cfg:        o.cfg,
		supervisor: o.supervisor,
		queue:      o.queue,
		logger:     o.logger,
		ctx:        runCtx,
		cancel:     cancel,
		out:        make(chan ports.Message),
		done:       make(chan struct{}),
		stop:       make(chan struct{}),
	}

	go session.run()

	return session, nil
}

// session — переподключающийся приём сообщений одной очереди.
type session struct {
	cfg        config.BrokerConfig
	supervisor *Supervisor
	queue      string
	logger     *slog.Logger

	ctx    context.Context
	cancel context.CancelFunc
	out    chan ports.Message
	done   chan struct{}
	stop   chan struct{}

	closeOnce sync.Once

	mu      sync.Mutex
	channel *amqp091.Channel
}

// Deliveries возвращает поток сообщений.
func (s *session) Deliveries() <-chan ports.Message {
	return s.out
}

// Close останавливает приём и закрывает канал.
//
// Канал закрывается только здесь, после того как потребитель дождался
// начатых сообщений: подтверждение на закрытом канале невозможно.
func (s *session) Close() error {
	s.closeOnce.Do(func() {
		close(s.stop)
		s.cancel()
	})
	<-s.done

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.channel != nil {
		// Неподтверждённые сообщения вернёт брокер после закрытия канала.
		_ = s.channel.Close()
		s.channel = nil
	}

	return nil
}

// run подключается, объявляет топологию, принимает сообщения и
// восстанавливает связь после обрыва.
func (s *session) run() {
	defer close(s.done)
	defer close(s.out)

	delay := s.cfg.ReconnectMin

	for {
		if s.stopped() {
			return
		}

		channel, closed, err := s.supervisor.Channel(s.ctx)
		if err != nil {
			if !s.pause(delay) {
				return
			}
			delay = growDelay(delay, s.cfg.ReconnectMax)
			continue
		}

		s.setChannel(channel)

		if prepareErr := s.prepare(channel); prepareErr != nil {
			s.logger.WarnContext(s.ctx, "Топология брокера не объявлена.",
				slog.String(observability.FieldErrorCode, "topology"),
				slog.String(observability.FieldQueue, s.queue))
			_ = channel.Close()
			s.setChannel(nil)
			if !s.pause(delay) {
				return
			}
			delay = growDelay(delay, s.cfg.ReconnectMax)
			continue
		}

		deliveries, err := channel.Consume(s.queue, "", false, false, false, false, nil)
		if err != nil {
			s.logger.WarnContext(s.ctx, "Приём сообщений не начат.",
				slog.String(observability.FieldErrorCode, "consume"),
				slog.String(observability.FieldQueue, s.queue))
			_ = channel.Close()
			s.setChannel(nil)
			if !s.pause(delay) {
				return
			}
			delay = growDelay(delay, s.cfg.ReconnectMax)
			continue
		}

		delay = s.cfg.ReconnectMin
		s.forward(channel, deliveries, closed)

		if s.stopped() {
			// Канал остаётся открытым: потребитель ещё подтверждает начатые
			// сообщения. Закроет его Close после ожидания начатых.
			return
		}

		_ = channel.Close()
		s.setChannel(nil)

		if !s.pause(delay) {
			return
		}
		delay = growDelay(delay, s.cfg.ReconnectMax)
	}
}

// prepare объявляет топологию и ограничивает число неподтверждённых сообщений.
func (s *session) prepare(channel *amqp091.Channel) error {
	if err := declare(channel, BuildTopology(s.cfg)); err != nil {
		return err
	}
	return channel.Qos(s.cfg.Prefetch, 0, false)
}

// forward переводит доставки брокера в поток портов до обрыва или остановки.
func (s *session) forward(channel *amqp091.Channel, deliveries <-chan amqp091.Delivery, closed <-chan *amqp091.Error) {
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.stop:
			return
		case closeErr := <-closed:
			// Причина закрытия канала уже записана в журнал отправителем.
			_ = closeErr
			return
		case delivery, ok := <-deliveries:
			if !ok {
				return
			}

			message := newMessage(channel, delivery, s.queue)

			select {
			case s.out <- message:
			case <-s.ctx.Done():
				return
			case <-s.stop:
				return
			case closeErr := <-closed:
				_ = closeErr
				return
			}
		}
	}
}

// stopped сообщает, что приём нужно прекратить.
func (s *session) stopped() bool {
	select {
	case <-s.stop:
		return true
	case <-s.ctx.Done():
		return true
	default:
		return false
	}
}

// pause ждёт паузу перед переподключением и сообщает, продолжать ли работу.
func (s *session) pause(delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-s.stop:
		return false
	case <-s.ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *session) setChannel(channel *amqp091.Channel) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channel = channel
}
