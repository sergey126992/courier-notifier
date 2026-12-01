package telegram

import (
	"context"
	"log/slog"
	"time"

	"github.com/sergey126992/courier-notifier/internal/ports"
)

// PollerOptions — настройки long polling.
type PollerOptions struct {
	// Bot — клиент Bot API.
	Bot ports.TelegramBot
	// Handler — обработчик апдейтов.
	Handler *UpdateHandler
	// Logger — журнал без персональных данных.
	Logger *slog.Logger
	// BatchSize — размер пачки апдейтов.
	BatchSize int
	// TimeoutSeconds — таймаут long polling.
	TimeoutSeconds int
	// Interval — пауза между проходами.
	Interval time.Duration
}

// PollStats — счётчики прохода: только числа, без данных апдейтов.
type PollStats struct {
	// Processed — обработано апдейтов.
	Processed int
	// Linked — привязано чатов.
	Linked int
	// Prompted — отправлено подсказок.
	Prompted int
	// Rejected — отклонено апдейтов.
	Rejected int
	// Ignored — пропущено апдейтов.
	Ignored int
	// Errors — ошибок получения и обработки.
	Errors int
}

// Poller — цикл long polling апдейтов бота.
type Poller struct {
	bot            ports.TelegramBot
	handler        *UpdateHandler
	logger         *slog.Logger
	batchSize      int
	timeoutSeconds int
	interval       time.Duration
}

// NewPoller создаёт цикл опроса.
func NewPoller(options PollerOptions) *Poller {
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	batch := options.BatchSize
	if batch < 1 {
		batch = 50
	}

	return &Poller{
		bot:            options.Bot,
		handler:        options.Handler,
		logger:         logger,
		batchSize:      batch,
		timeoutSeconds: max(0, options.TimeoutSeconds),
		interval:       options.Interval,
	}
}

// Run опрашивает бота до отмены контекста.
func (p *Poller) Run(ctx context.Context) PollStats {
	stats := PollStats{}
	offset := (*int64)(nil)

	for {
		next := p.Once(ctx, offset, &stats)
		if next != nil {
			offset = next
		}

		if !p.wait(ctx) {
			return stats
		}
	}
}

// Once выполняет один проход и возвращает смещение следующего запроса.
func (p *Poller) Once(ctx context.Context, offset *int64, stats *PollStats) *int64 {
	updates, err := p.bot.GetUpdates(ctx, offset, p.batchSize, p.timeoutSeconds)
	if err != nil {
		stats.Errors++
		p.logger.WarnContext(ctx, "Получение апдейтов Telegram завершилось ошибкой.",
			slog.String("channel", "telegram"),
			slog.String("status", "error"))

		return offset
	}

	for _, update := range updates {
		result, handleErr := p.handler.Handle(ctx, update)
		if handleErr != nil {
			stats.Errors++
			p.logger.WarnContext(ctx, "Обработка апдейта Telegram завершилась ошибкой.",
				slog.String("channel", "telegram"),
				slog.String("status", "error"))
		}

		stats.Processed++
		switch result {
		case UpdateLinked:
			stats.Linked++
		case UpdatePrompted:
			stats.Prompted++
		case UpdateRejected:
			stats.Rejected++
		case UpdateIgnored:
			stats.Ignored++
		}

		next := update.UpdateID + 1
		offset = &next
	}

	return offset
}

// wait выдерживает паузу между проходами и реагирует на отмену контекста.
func (p *Poller) wait(ctx context.Context) bool {
	if p.interval <= 0 {
		select {
		case <-ctx.Done():
			return false
		default:
			return true
		}
	}

	timer := time.NewTimer(p.interval)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
