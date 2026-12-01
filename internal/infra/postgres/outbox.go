package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sergey126992/courier-notifier/internal/ports"
)

const outboxColumns = `id, message_id, event_type, schema_version, aggregate_type, aggregate_id,
	payload, correlation_id, published_at, attempts, last_error, available_at, created_at`

// OutboxRepository — очередь обратных событий.
type OutboxRepository struct{}

var _ ports.OutboxRepository = (*OutboxRepository)(nil)

// NewOutboxRepository создаёт репозиторий Outbox.
func NewOutboxRepository() *OutboxRepository { return &OutboxRepository{} }

// Insert добавляет обратное событие.
func (r *OutboxRepository) Insert(ctx context.Context, q ports.Querier, record ports.OutboxRecord) (ports.OutboxRecord, error) {
	availableAt := any(nil)
	if !record.AvailableAt.IsZero() {
		availableAt = record.AvailableAt
	}

	row := q.QueryRow(ctx, `INSERT INTO outbox_messages (
			message_id, event_type, schema_version, aggregate_type, aggregate_id,
			payload, correlation_id, available_at
		) VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2, $3, $4, $5,
			$6::jsonb, $7, COALESCE($8::timestamptz, now())
		) RETURNING `+outboxColumns,
		record.MessageID,
		record.EventType,
		record.SchemaVersion,
		record.AggregateType,
		record.AggregateID,
		record.Payload,
		nullableStringPointer(record.CorrelationID),
		availableAt,
	)

	saved, err := scanOutbox(row)
	if err != nil {
		if isUniqueViolation(err) {
			return ports.OutboxRecord{}, fmt.Errorf("%w: обратное событие", ports.ErrAlreadyExists)
		}
		return ports.OutboxRecord{}, fmt.Errorf("вставка обратного события: %w", err)
	}
	return saved, nil
}

// MarkPublished выставляет момент публикации после подтверждения.
func (r *OutboxRepository) MarkPublished(ctx context.Context, q ports.Querier, messageID string, at time.Time) error {
	result, err := q.Exec(ctx, `UPDATE outbox_messages SET published_at = $2
		WHERE message_id = $1::uuid AND published_at IS NULL`, messageID, at)
	if err != nil {
		return fmt.Errorf("отметка публикации: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("%w: обратное событие", ports.ErrStateConflict)
	}
	return nil
}

// MarkFailed увеличивает число попыток и переносит момент готовности.
func (r *OutboxRepository) MarkFailed(ctx context.Context, q ports.Querier, messageID, errorText string, availableAt time.Time) (int, error) {
	var attempts int16
	err := q.QueryRow(ctx, `UPDATE outbox_messages
		SET attempts = attempts + 1, last_error = $2, available_at = $3
		WHERE message_id = $1::uuid
		RETURNING attempts`, messageID, errorText, availableAt).Scan(&attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("%w: обратное событие", ports.ErrNotFound)
	}
	if err != nil {
		return 0, fmt.Errorf("ошибка публикации обратного события: %w", err)
	}
	return int(attempts), nil
}

// MarkUnprocessable помечает событие непубликуемым без серии повторов.
func (r *OutboxRepository) MarkUnprocessable(ctx context.Context, q ports.Querier, messageID, errorText string, maxAttempts int) error {
	result, err := q.Exec(ctx, `UPDATE outbox_messages
		SET attempts = $3, last_error = $2, available_at = now()
		WHERE message_id = $1::uuid AND published_at IS NULL`, messageID, errorText, maxAttempts)
	if err != nil {
		return fmt.Errorf("пометка обратного события непубликуемым: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("%w: обратное событие", ports.ErrNotFound)
	}
	return nil
}

// ListPending отдаёт неопубликованные события пачкой с SKIP LOCKED.
//
// Вызывается только внутри транзакции: блокировка строк держится до COMMIT.
func (r *OutboxRepository) ListPending(ctx context.Context, q ports.Querier, limit int) ([]ports.OutboxRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := q.Query(ctx, `SELECT `+outboxColumns+` FROM outbox_messages
		WHERE published_at IS NULL AND available_at <= now()
		ORDER BY available_at, created_at, id
		FOR UPDATE SKIP LOCKED
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("выборка обратных событий: %w", err)
	}
	defer rows.Close()

	records := make([]ports.OutboxRecord, 0)
	for rows.Next() {
		record, err := scanOutbox(rows)
		if err != nil {
			return nil, fmt.Errorf("чтение обратного события: %w", err)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("чтение обратных событий: %w", err)
	}
	return records, nil
}

// ClaimPending берёт пачку неопубликованных событий и переносит момент
// готовности вперёд на время аренды.
//
// Блокировка строк живёт до COMMIT транзакции выборки; публикация идёт уже
// вне транзакции, поэтому второй публикатор не возьмёт те же строки, пока
// аренда не истечёт.
func (r *OutboxRepository) ClaimPending(ctx context.Context, q ports.Querier, limit int, leaseUntil time.Time, maxAttempts int) ([]ports.OutboxRecord, error) {
	if limit <= 0 {
		limit = 50
	}

	rows, err := q.Query(ctx, `WITH claimed AS (
			SELECT id FROM outbox_messages
			WHERE published_at IS NULL AND available_at <= now() AND attempts < $3
			ORDER BY available_at, created_at, id
			FOR UPDATE SKIP LOCKED
			LIMIT $1
		)
		UPDATE outbox_messages m
		SET available_at = $2
		FROM claimed
		WHERE m.id = claimed.id
		RETURNING `+prefixedOutboxColumns("m"), limit, leaseUntil, maxAttempts)
	if err != nil {
		return nil, fmt.Errorf("захват обратных событий: %w", err)
	}
	defer rows.Close()

	records := make([]ports.OutboxRecord, 0)
	for rows.Next() {
		record, scanErr := scanOutbox(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("чтение обратного события: %w", scanErr)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("чтение обратных событий: %w", err)
	}
	return records, nil
}

func prefixedOutboxColumns(alias string) string {
	return alias + `.id, ` + alias + `.message_id, ` + alias + `.event_type, ` + alias + `.schema_version, ` + alias + `.aggregate_type, ` + alias + `.aggregate_id,
		` + alias + `.payload, ` + alias + `.correlation_id, ` + alias + `.published_at, ` + alias + `.attempts, ` + alias + `.last_error, ` + alias + `.available_at, ` + alias + `.created_at`
}

func scanOutbox(row ports.Row) (ports.OutboxRecord, error) {
	var (
		id            int64
		messageID     string
		eventType     string
		schemaVersion string
		aggregateType string
		aggregateID   int64
		payload       []byte
		correlationID *string
		publishedAt   *time.Time
		attempts      int16
		lastError     *string
		availableAt   time.Time
		createdAt     time.Time
	)
	if err := row.Scan(&id, &messageID, &eventType, &schemaVersion, &aggregateType, &aggregateID,
		&payload, &correlationID, &publishedAt, &attempts, &lastError, &availableAt, &createdAt); err != nil {
		return ports.OutboxRecord{}, err
	}

	return ports.OutboxRecord{
		ID:            id,
		MessageID:     messageID,
		EventType:     eventType,
		SchemaVersion: schemaVersion,
		AggregateType: aggregateType,
		AggregateID:   aggregateID,
		Payload:       payload,
		CorrelationID: correlationID,
		PublishedAt:   publishedAt,
		Attempts:      int(attempts),
		LastError:     lastError,
		AvailableAt:   availableAt,
		CreatedAt:     createdAt,
	}, nil
}

func nullableStringPointer(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}
