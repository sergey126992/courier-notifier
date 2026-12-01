package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability/metrics"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// MetricsRepository собирает тяжёлые показатели из базы.
//
// Запросы выполняются только задачей снимка: маршрут метрик к репозиторию
// не обращается.
type MetricsRepository struct {
	queries ports.Querier
	clock   ports.Clock
}

var _ metrics.Sources = (*MetricsSources)(nil)

// NewMetricsRepository создаёт источник показателей базы.
func NewMetricsRepository(queries ports.Querier, clock ports.Clock) *MetricsRepository {
	return &MetricsRepository{queries: queries, clock: clock}
}

// MetricsSources объединяет базу и рабочие очереди брокера в один источник.
type MetricsSources struct {
	// Database — источник значений из базы.
	Database *MetricsRepository
	// Broker — источник состояния рабочих очередей.
	Broker metrics.Sources
}

// DlqDepth читает глубину очереди отказов по каналу и состоянию.
func (s *MetricsSources) DlqDepth(ctx context.Context) ([]metrics.DlqDepthItem, error) {
	if s.Database == nil {
		return nil, nil
	}

	return s.Database.DlqDepth(ctx)
}

// Queues читает состояние рабочих очередей брокера.
func (s *MetricsSources) Queues(ctx context.Context) ([]metrics.QueueStat, error) {
	if s.Broker == nil {
		return nil, nil
	}

	return s.Broker.Queues(ctx)
}

// OldestUnpublished возвращает возраст самого старого неопубликованного события.
func (s *MetricsSources) OldestUnpublished(ctx context.Context) (time.Duration, error) {
	if s.Database == nil {
		return 0, nil
	}

	return s.Database.OldestUnpublished(ctx)
}

// DlqDepth считает записи очереди отказов по каналу и состоянию.
func (r *MetricsRepository) DlqDepth(ctx context.Context) ([]metrics.DlqDepthItem, error) {
	if r.queries == nil {
		return nil, nil
	}

	rows, err := r.queries.Query(ctx, `SELECT channel, state, count(*) FROM dlq_entries GROUP BY channel, state`)
	if err != nil {
		return nil, errors.New("источник показателей недоступен")
	}
	defer rows.Close()

	items := make([]metrics.DlqDepthItem, 0, 4)
	for rows.Next() {
		var channel string
		var state string
		var count int64

		if scanErr := rows.Scan(&channel, &state, &count); scanErr != nil {
			return nil, errors.New("глубина очереди отказов не прочитана")
		}

		items = append(items, metrics.DlqDepthItem{
			Channel: domain.Channel(channel),
			State:   domain.DlqState(state),
			Value:   float64(count),
		})
	}
	if rows.Err() != nil {
		return nil, errors.New("глубина очереди отказов не прочитана")
	}

	return items, nil
}

// OldestUnpublished возвращает возраст самого старого неопубликованного события.
//
// Нет неопубликованных событий — возраст ноль: очередь пуста.
func (r *MetricsRepository) OldestUnpublished(ctx context.Context) (time.Duration, error) {
	if r.queries == nil {
		return 0, nil
	}

	rows, err := r.queries.Query(ctx, `SELECT min(created_at) FROM outbox_messages WHERE published_at IS NULL`)
	if err != nil {
		return 0, errors.New("источник показателей недоступен")
	}
	defer rows.Close()

	if !rows.Next() {
		if rows.Err() != nil {
			return 0, errors.New("возраст Outbox не прочитан")
		}

		return 0, nil
	}

	var createdAt *time.Time
	if scanErr := rows.Scan(&createdAt); scanErr != nil {
		return 0, errors.New("возраст Outbox не прочитан")
	}
	if createdAt == nil {
		return 0, nil
	}

	age := r.clock.Now().Sub(*createdAt)
	if age < 0 {
		return 0, nil
	}

	return age, nil
}
