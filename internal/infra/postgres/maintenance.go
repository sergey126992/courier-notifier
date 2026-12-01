package postgres

import (
	"context"
	"fmt"

	"github.com/sergey126992/courier-notifier/internal/ports"
)

// MaintenanceRepository — очистка строк по срокам хранения.
type MaintenanceRepository struct{}

var _ ports.MaintenanceRepository = (*MaintenanceRepository)(nil)

// NewMaintenanceRepository создаёт репозиторий очистки.
func NewMaintenanceRepository() *MaintenanceRepository { return &MaintenanceRepository{} }

// Purge удаляет строки старше переданных моментов.
//
// Очередь необработанных чистится только в состоянии «разобрано»: открытые
// и поставленные в повтор записи остаются рабочим списком.
func (r *MaintenanceRepository) Purge(ctx context.Context, q ports.Querier, cutoffs ports.PurgeCutoffs) (ports.PurgeCounts, error) {
	var counts ports.PurgeCounts

	deleted, err := q.Exec(ctx, `DELETE FROM dlq_entries
		WHERE state = 'resolved' AND COALESCE(resolved_at, failed_at) < $1`, cutoffs.DLQ)
	if err != nil {
		return counts, fmt.Errorf("очистка DLQ: %w", err)
	}
	counts.DLQ = deleted.RowsAffected()

	deleted, err = q.Exec(ctx, `DELETE FROM inbox_messages WHERE created_at < $1`, cutoffs.Inbox)
	if err != nil {
		return counts, fmt.Errorf("очистка Inbox: %w", err)
	}
	counts.Inbox = deleted.RowsAffected()

	deleted, err = q.Exec(ctx, `DELETE FROM notifications WHERE created_at < $1`, cutoffs.Notifications)
	if err != nil {
		return counts, fmt.Errorf("очистка журнала: %w", err)
	}
	counts.Notifications = deleted.RowsAffected()

	deleted, err = q.Exec(ctx, `DELETE FROM push_messages WHERE created_at < $1`, cutoffs.Push)
	if err != nil {
		return counts, fmt.Errorf("очистка журнала push: %w", err)
	}
	counts.Push = deleted.RowsAffected()

	deleted, err = q.Exec(ctx, `DELETE FROM notification_dedup WHERE created_at < $1`, cutoffs.Dedup)
	if err != nil {
		return counts, fmt.Errorf("очистка ключей дедупликации: %w", err)
	}
	counts.Dedup = deleted.RowsAffected()

	return counts, nil
}

// Count считает строки, которые удалила бы очистка.
//
// Сухой прогон ничего не меняет: те же условия, но только подсчёт.
func (r *MaintenanceRepository) Count(ctx context.Context, q ports.Querier, cutoffs ports.PurgeCutoffs) (ports.PurgeCounts, error) {
	var counts ports.PurgeCounts

	if err := countRows(ctx, q, &counts.DLQ, `SELECT count(*) FROM dlq_entries
		WHERE state = 'resolved' AND COALESCE(resolved_at, failed_at) < $1`, cutoffs.DLQ); err != nil {
		return counts, fmt.Errorf("подсчёт DLQ: %w", err)
	}
	if err := countRows(ctx, q, &counts.Inbox, `SELECT count(*) FROM inbox_messages WHERE created_at < $1`, cutoffs.Inbox); err != nil {
		return counts, fmt.Errorf("подсчёт Inbox: %w", err)
	}
	if err := countRows(ctx, q, &counts.Notifications, `SELECT count(*) FROM notifications WHERE created_at < $1`, cutoffs.Notifications); err != nil {
		return counts, fmt.Errorf("подсчёт журнала: %w", err)
	}
	if err := countRows(ctx, q, &counts.Push, `SELECT count(*) FROM push_messages WHERE created_at < $1`, cutoffs.Push); err != nil {
		return counts, fmt.Errorf("подсчёт журнала push: %w", err)
	}
	if err := countRows(ctx, q, &counts.Dedup, `SELECT count(*) FROM notification_dedup WHERE created_at < $1`, cutoffs.Dedup); err != nil {
		return counts, fmt.Errorf("подсчёт ключей дедупликации: %w", err)
	}

	return counts, nil
}

// countRows выполняет подсчёт и записывает результат.
func countRows(ctx context.Context, q ports.Querier, target *int64, query string, args ...any) error {
	row := q.QueryRow(ctx, query, args...)
	return row.Scan(target)
}
