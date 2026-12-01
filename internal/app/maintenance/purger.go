// Package maintenance содержит очистку данных по срокам хранения.
package maintenance

import (
	"context"
	"time"

	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Retention — сроки хранения данных сервиса.
type Retention struct {
	DLQ           time.Duration
	Inbox         time.Duration
	Notifications time.Duration
	Push          time.Duration
	Dedup         time.Duration
}

// Purger удаляет строки старше сроков хранения.
type Purger struct {
	queries   ports.Querier
	repo      ports.MaintenanceRepository
	clock     ports.Clock
	retention Retention
}

// NewPurger создаёт сценарий очистки.
func NewPurger(queries ports.Querier, repo ports.MaintenanceRepository, clock ports.Clock, retention Retention) *Purger {
	return &Purger{queries: queries, repo: repo, clock: clock, retention: retention}
}

// Purge выполняет очистку и возвращает число удалённых строк по таблицам.
func (p *Purger) Purge(ctx context.Context) (ports.PurgeCounts, error) {
	return p.repo.Purge(ctx, p.queries, p.cutoffs())
}

// Preview считает объём предстоящей очистки, не меняя данные.
func (p *Purger) Preview(ctx context.Context) (ports.PurgeCounts, error) {
	return p.repo.Count(ctx, p.queries, p.cutoffs())
}

// cutoffs переводит сроки хранения в моменты отсечения.
func (p *Purger) cutoffs() ports.PurgeCutoffs {
	now := p.clock.Now()

	return ports.PurgeCutoffs{
		DLQ:           now.Add(-p.retention.DLQ),
		Inbox:         now.Add(-p.retention.Inbox),
		Notifications: now.Add(-p.retention.Notifications),
		Push:          now.Add(-p.retention.Push),
		Dedup:         now.Add(-p.retention.Dedup),
	}
}
