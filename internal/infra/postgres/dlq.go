package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

const dlqColumns = `id, notification_id, channel, state, event_id, event_type, order_id,
	recipient_id, recipient_role, error_class, error_code, attempts, correlation_id,
	failed_at, replay_count, last_replayed_at, resolved_at, created_at, updated_at`

// DlqRepository — очередь разбора отказов.
type DlqRepository struct{}

var _ ports.DlqRepository = (*DlqRepository)(nil)

// NewDlqRepository создаёт репозиторий очереди разбора.
func NewDlqRepository() *DlqRepository { return &DlqRepository{} }

// Insert добавляет запись разбора; пара «уведомление — канал» уникальна.
func (r *DlqRepository) Insert(ctx context.Context, q ports.Querier, record ports.DlqRecord) (ports.DlqRecord, error) {
	row := q.QueryRow(ctx, `INSERT INTO dlq_entries (
			notification_id, channel, state, event_id, event_type, order_id,
			recipient_id, recipient_role, error_class, error_code, attempts,
			correlation_id, failed_at, replay_count, last_replayed_at, resolved_at
		) VALUES (
			$1, $2, $3, $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16
		) RETURNING `+dlqColumns,
		record.NotificationID.Int64(),
		string(record.Channel),
		string(record.State),
		string(record.EventID),
		string(record.EventType),
		nullableInt64(record.OrderID),
		int64(record.RecipientID),
		string(record.RecipientRole),
		nullableStringPointer(record.ErrorClass),
		nullableStringPointer(record.ErrorCode),
		smallintClamp(record.Attempts),
		nullableStringPointer(record.CorrelationID),
		record.FailedAt,
		record.ReplayCount,
		record.LastReplayedAt,
		record.ResolvedAt,
	)
	saved, err := scanDlq(row)
	if err != nil {
		if isUniqueViolation(err) {
			return ports.DlqRecord{}, fmt.Errorf("%w: запись DLQ", ports.ErrAlreadyExists)
		}
		return ports.DlqRecord{}, fmt.Errorf("вставка записи DLQ: %w", err)
	}
	return saved, nil
}

// SetState меняет состояние записи разбора.
func (r *DlqRepository) SetState(ctx context.Context, q ports.Querier, notificationID domain.NotificationID, channel domain.Channel, state domain.DlqState, resolvedAt *time.Time) error {
	if !state.Valid() {
		return fmt.Errorf("%w: состояние DLQ", ports.ErrInvalidArgument)
	}
	result, err := q.Exec(ctx, `UPDATE dlq_entries
		SET state = $3, resolved_at = $4, updated_at = now()
		WHERE notification_id = $1 AND channel = $2`,
		notificationID.Int64(), string(channel), string(state), resolvedAt)
	if err != nil {
		return fmt.Errorf("смена состояния DLQ: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("%w: запись DLQ", ports.ErrNotFound)
	}
	return nil
}

// UpsertOpen создаёт запись отказа или возвращает существующую в «открыто».
//
// Снимок обновляется, история разбора (replay_count, last_replayed_at) сохраняется.
func (r *DlqRepository) UpsertOpen(ctx context.Context, q ports.Querier, record ports.DlqRecord) (ports.DlqRecord, error) {
	row := q.QueryRow(ctx, `INSERT INTO dlq_entries (
			notification_id, channel, state, event_id, event_type, order_id,
			recipient_id, recipient_role, error_class, error_code, attempts,
			correlation_id, failed_at
		) VALUES (
			$1, $2, 'open', $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12
		)
		ON CONFLICT (notification_id, channel) DO UPDATE SET
			state = 'open',
			event_id = EXCLUDED.event_id,
			event_type = EXCLUDED.event_type,
			order_id = EXCLUDED.order_id,
			recipient_id = EXCLUDED.recipient_id,
			recipient_role = EXCLUDED.recipient_role,
			error_class = EXCLUDED.error_class,
			error_code = EXCLUDED.error_code,
			attempts = EXCLUDED.attempts,
			correlation_id = EXCLUDED.correlation_id,
			failed_at = EXCLUDED.failed_at,
			resolved_at = NULL,
			updated_at = now()
		RETURNING `+dlqColumns,
		record.NotificationID.Int64(),
		string(record.Channel),
		string(record.EventID),
		string(record.EventType),
		nullableInt64(record.OrderID),
		int64(record.RecipientID),
		string(record.RecipientRole),
		nullableStringPointer(record.ErrorClass),
		nullableStringPointer(record.ErrorCode),
		smallintClamp(record.Attempts),
		nullableStringPointer(record.CorrelationID),
		record.FailedAt,
	)
	saved, err := scanDlq(row)
	if err != nil {
		return ports.DlqRecord{}, fmt.Errorf("запись DLQ: %w", err)
	}
	return saved, nil
}

// Resolve закрывает запись канала; отсутствующая запись — не ошибка.
func (r *DlqRepository) Resolve(ctx context.Context, q ports.Querier, notificationID domain.NotificationID, channel domain.Channel, at time.Time) error {
	_, err := q.Exec(ctx, `UPDATE dlq_entries
		SET state = 'resolved', resolved_at = $3, updated_at = now()
		WHERE notification_id = $1 AND channel = $2 AND state <> 'resolved'`,
		notificationID.Int64(), string(channel), at)
	if err != nil {
		return fmt.Errorf("закрытие записи DLQ: %w", err)
	}
	return nil
}

// FindByID читает запись под блокировкой строки.
func (r *DlqRepository) FindByID(ctx context.Context, q ports.Querier, id int64) (ports.DlqRecord, error) {
	row := q.QueryRow(ctx, `SELECT `+dlqColumns+` FROM dlq_entries WHERE id = $1 FOR UPDATE`, id)
	record, err := scanDlq(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.DlqRecord{}, fmt.Errorf("%w: запись DLQ %d", ports.ErrNotFound, id)
	}
	if err != nil {
		return ports.DlqRecord{}, fmt.Errorf("чтение записи DLQ: %w", err)
	}
	return record, nil
}

// MarkReplayed переводит запись в «повтор поставлен» и считает повтор.
func (r *DlqRepository) MarkReplayed(ctx context.Context, q ports.Querier, id int64, at time.Time) (ports.DlqRecord, error) {
	row := q.QueryRow(ctx, `UPDATE dlq_entries
		SET state = 'replayed', replay_count = replay_count + 1,
		    last_replayed_at = $2, updated_at = now()
		WHERE id = $1 AND state <> 'resolved'
		RETURNING `+dlqColumns, id, at)
	record, err := scanDlq(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.DlqRecord{}, fmt.Errorf("%w: запись DLQ %d", ports.ErrStateConflict, id)
	}
	if err != nil {
		return ports.DlqRecord{}, fmt.Errorf("повтор записи DLQ: %w", err)
	}
	return record, nil
}

// PurgeResolved удаляет разобранные записи старше момента.
func (r *DlqRepository) PurgeResolved(ctx context.Context, q ports.Querier, before time.Time) (int64, error) {
	result, err := q.Exec(ctx, `DELETE FROM dlq_entries
		WHERE state = 'resolved' AND COALESCE(resolved_at, failed_at) < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("очистка записей DLQ: %w", err)
	}
	return result.RowsAffected(), nil
}

// ListPage читает страницу очереди отказов по идентификатору вниз.
//
// Снимок записи не содержит тела сообщения и персональных данных.
func (r *DlqRepository) ListPage(ctx context.Context, q ports.Querier, filter ports.DlqPageFilter) ([]ports.DlqRecord, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}

	var channel, state any
	if filter.Channel != nil {
		channel = string(*filter.Channel)
	}
	if filter.State != nil {
		state = string(*filter.State)
	}

	var from, to, beforeID any
	if filter.From != nil {
		from = *filter.From
	}
	if filter.To != nil {
		to = *filter.To
	}
	if filter.BeforeID != nil {
		beforeID = *filter.BeforeID
	}

	rows, err := q.Query(ctx, `SELECT `+dlqColumns+` FROM dlq_entries
		WHERE ($1::text IS NULL OR channel = $1)
		  AND ($2::text IS NULL OR state = $2)
		  AND ($3::timestamptz IS NULL OR failed_at >= $3)
		  AND ($4::timestamptz IS NULL OR failed_at <= $4)
		  AND ($5::bigint IS NULL OR id < $5)
		ORDER BY id DESC
		LIMIT $6`,
		channel, state, from, to, beforeID, limit)
	if err != nil {
		return nil, fmt.Errorf("выборка страницы очереди отказов: %w", err)
	}
	defer rows.Close()

	entries := make([]ports.DlqRecord, 0)
	for rows.Next() {
		entry, scanErr := scanDlq(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("чтение страницы очереди отказов: %w", scanErr)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("чтение страницы очереди отказов: %w", err)
	}

	return entries, nil
}

func scanDlq(row ports.Row) (ports.DlqRecord, error) {
	var (
		id             int64
		notificationID int64
		channel        string
		state          string
		eventID        string
		eventType      string
		orderID        *int64
		recipientID    int64
		recipientRole  string
		errorClass     *string
		errorCode      *string
		attempts       int16
		correlationID  *string
		failedAt       time.Time
		replayCount    int32
		lastReplayedAt *time.Time
		resolvedAt     *time.Time
		createdAt      time.Time
		updatedAt      time.Time
	)
	if err := row.Scan(&id, &notificationID, &channel, &state, &eventID, &eventType, &orderID,
		&recipientID, &recipientRole, &errorClass, &errorCode, &attempts, &correlationID,
		&failedAt, &replayCount, &lastReplayedAt, &resolvedAt, &createdAt, &updatedAt); err != nil {
		return ports.DlqRecord{}, err
	}

	return ports.DlqRecord{
		ID:             id,
		NotificationID: domain.NotificationID(notificationID),
		Channel:        domain.Channel(channel),
		State:          domain.DlqState(state),
		EventID:        domain.EventID(eventID),
		EventType:      domain.EventType(eventType),
		OrderID:        orderID,
		RecipientID:    domain.RecipientID(recipientID),
		RecipientRole:  domain.RecipientRole(recipientRole),
		ErrorClass:     errorClass,
		ErrorCode:      errorCode,
		Attempts:       int(attempts),
		CorrelationID:  correlationID,
		FailedAt:       failedAt,
		ReplayCount:    int(replayCount),
		LastReplayedAt: lastReplayedAt,
		ResolvedAt:     resolvedAt,
		CreatedAt:      createdAt,
		UpdatedAt:      updatedAt,
	}, nil
}

func nullableInt64(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}
