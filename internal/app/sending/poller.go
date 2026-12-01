package sending

import (
	"context"
	"log/slog"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Summary — сводка одного прохода поллера.
type Summary struct {
	// Claimed — строк взято в работу.
	Claimed int
	// Sent — успешно отправлено.
	Sent int
	// Failed — окончательно отказано.
	Failed int
	// Retried — отложено на повтор.
	Retried int
	// Errors — сбои обработки строки.
	Errors int
}

// Poller берёт пачку готовых строк и выполняет по одной попытке.
//
// Ошибка одной строки не прерывает проход: каждая строка фиксируется
// отдельной транзакцией, паника ограничена рамками строки.
type Poller struct {
	scenario      *Scenario
	notifications ports.NotificationRepository
	logger        *slog.Logger
	batchSize     int
	interval      time.Duration
}

// NewPoller собирает поллер отправки.
func NewPoller(scenario *Scenario, notifications ports.NotificationRepository, logger *slog.Logger, batchSize int, interval time.Duration) *Poller {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if batchSize < 1 {
		batchSize = 1
	}
	if interval <= 0 {
		interval = time.Second
	}

	return &Poller{
		scenario:      scenario,
		notifications: notifications,
		logger:        logger,
		batchSize:     batchSize,
		interval:      interval,
	}
}

// Run выполняет проходы до отмены контекста.
//
// Пустая пачка не приводит к циклу без паузы: между проходами выдерживается
// интервал из настроек.
func (p *Poller) Run(ctx context.Context) error {
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}

		if _, err := p.RunOnce(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			p.logger.WarnContext(ctx, "Проход отправки не выполнен.",
				slog.String(observability.FieldErrorCode, "send-pass"))
		}

		timer.Reset(p.interval)
	}
}

// RunOnce берёт одну пачку готовых строк и отправляет каждую изолированно.
func (p *Poller) RunOnce(ctx context.Context) (Summary, error) {
	notifications, err := p.notifications.ClaimReady(ctx, p.batchSize)
	if err != nil {
		return Summary{}, err
	}

	summary := Summary{Claimed: len(notifications)}

	for _, notification := range notifications {
		status, sendErr := p.sendOne(ctx, notification.ID)
		if sendErr != nil {
			summary.Errors++
			p.logger.WarnContext(ctx, "Строка отправки не обработана.",
				slog.Int64(observability.FieldNotificationID, notification.ID.Int64()),
				slog.String(observability.FieldErrorCode, "send-row"))
			continue
		}

		switch status {
		case domain.NotificationStatusSent:
			summary.Sent++
		case domain.NotificationStatusError:
			summary.Retried++
		default:
			summary.Failed++
		}
	}

	return summary, nil
}

// sendOne отправляет строку, ограничивая панику рамками одной строки.
func (p *Poller) sendOne(ctx context.Context, id domain.NotificationID) (status domain.NotificationStatus, err error) {
	defer func() {
		if recover() != nil {
			status = domain.NotificationStatusFailed
			err = domain.ErrProgram
		}
	}()

	return p.scenario.Send(ctx, id)
}
