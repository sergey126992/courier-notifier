package amqp

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Supervisor держит одно соединение процесса с брокером и открывает каналы.
//
// Повторное подключение выполняется с нарастающей паузой: недоступный брокер
// не роняет процесс, а приём приостанавливается до восстановления связи.
type Supervisor struct {
	cfg    config.BrokerConfig
	logger *slog.Logger

	mu   sync.Mutex
	conn *amqp091.Connection
}

// NewSupervisor создаёт супервизор соединения с брокером.
func NewSupervisor(cfg config.BrokerConfig, logger *slog.Logger) *Supervisor {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Supervisor{cfg: cfg, logger: logger}
}

// Channel открывает новый канал на живом соединении.
//
// Канал принадлежит одной горутине: публикация сериализуется, приём идёт
// в цикле своего потребителя.
func (s *Supervisor) Channel(ctx context.Context) (*amqp091.Channel, <-chan *amqp091.Error, error) {
	conn, err := s.connection(ctx)
	if err != nil {
		return nil, nil, err
	}

	channel, err := conn.Channel()
	if err != nil {
		// Соединение могло закрыться между проверкой и открытием канала.
		s.reset()
		return nil, nil, fmt.Errorf("%w: канал не открыт", ports.ErrBrokerUnavailable)
	}

	return channel, channel.NotifyClose(make(chan *amqp091.Error, 1)), nil
}

// connection возвращает живое соединение, повторяя попытки с нарастающей
// паузой до отмены контекста.
func (s *Supervisor) connection(ctx context.Context) (*amqp091.Connection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.conn != nil && !s.conn.IsClosed() {
		return s.conn, nil
	}
	s.closeLocked()

	delay := s.cfg.ReconnectMin
	for attempt := 1; ; attempt++ {
		conn, err := dial(ctx, s.cfg)
		if err == nil {
			s.conn = conn
			s.logger.InfoContext(ctx, "Соединение с брокером установлено.",
				slog.String(observability.FieldStatus, "connected"))
			return conn, nil
		}

		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		s.logger.WarnContext(ctx, "Брокер недоступен; повтор подключения.",
			slog.String(observability.FieldErrorCode, "broker-unavailable"),
			slog.Int(observability.FieldAttempt, attempt))

		if !sleepContext(ctx, delay) {
			return nil, ctx.Err()
		}
		delay = growDelay(delay, s.cfg.ReconnectMax)
	}
}

// Reset закрывает текущее соединение, чтобы следующая операция подключилась
// заново. Используется при обрыве, который клиент не заметил сразу.
func (s *Supervisor) Reset() {
	s.reset()
}

// reset закрывает текущее соединение, чтобы следующая операция подключилась заново.
func (s *Supervisor) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeLocked()
}

func (s *Supervisor) closeLocked() {
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

// sleepContext ждёт паузу и сообщает, продолжать ли работу.
func sleepContext(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// growDelay удваивает паузу, не выходя за предел.
func growDelay(delay, limit time.Duration) time.Duration {
	next := delay * 2
	if next <= 0 || next > limit {
		return limit
	}
	return next
}
