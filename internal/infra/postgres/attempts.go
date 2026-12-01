package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// AttemptRepository — история попыток на явном SQL.
type AttemptRepository struct{}

var _ ports.AttemptRepository = (*AttemptRepository)(nil)

// NewAttemptRepository создаёт репозиторий попыток.
func NewAttemptRepository() *AttemptRepository { return &AttemptRepository{} }

// Insert добавляет попытку; история не переписывается.
func (r *AttemptRepository) Insert(ctx context.Context, q ports.Querier, record ports.AttemptRecord) (ports.AttemptRecord, error) {
	if !record.Status.Valid() {
		return ports.AttemptRecord{}, fmt.Errorf("%w: состояние попытки", ports.ErrInvalidArgument)
	}
	if record.Attempt.Number <= 0 {
		return ports.AttemptRecord{}, fmt.Errorf("%w: номер попытки", ports.ErrInvalidArgument)
	}

	createdAt := record.Attempt.At
	if createdAt.IsZero() {
		return ports.AttemptRecord{}, fmt.Errorf("%w: момент попытки", ports.ErrInvalidArgument)
	}

	row := q.QueryRow(ctx, `INSERT INTO notification_attempts (
			notification_id, attempt, status, error_class, error_code, error_message, provider_code, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, notification_id, attempt, status, error_class, error_code, error_message, provider_code, created_at`,
		record.NotificationID.Int64(),
		smallintClamp(record.Attempt.Number),
		string(record.Status),
		nullableAttemptClass(record.Attempt.Class),
		nullableErrorCode(record.Attempt.Code),
		nullableString(domain.SanitizeMessage(record.Attempt.Message)),
		nullableString(strings.TrimSpace(record.Attempt.ProviderCode)),
		createdAt,
	)

	saved, err := scanAttempt(row)
	if err != nil {
		if isUniqueViolation(err) {
			return ports.AttemptRecord{}, fmt.Errorf("%w: попытка", ports.ErrAlreadyExists)
		}
		return ports.AttemptRecord{}, fmt.Errorf("вставка попытки: %w", err)
	}
	return saved, nil
}

// ListByNotification отдаёт попытки в порядке добавления.
func (r *AttemptRepository) ListByNotification(ctx context.Context, q ports.Querier, notificationID domain.NotificationID) ([]ports.AttemptRecord, error) {
	rows, err := q.Query(ctx, `SELECT id, notification_id, attempt, status, error_class, error_code, error_message, provider_code, created_at
		FROM notification_attempts WHERE notification_id = $1 ORDER BY created_at, id`, notificationID.Int64())
	if err != nil {
		return nil, fmt.Errorf("выборка попыток: %w", err)
	}
	defer rows.Close()

	records := make([]ports.AttemptRecord, 0)
	for rows.Next() {
		record, err := scanAttempt(rows)
		if err != nil {
			return nil, fmt.Errorf("чтение попытки: %w", err)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("чтение попыток: %w", err)
	}
	return records, nil
}

func scanAttempt(row ports.Row) (ports.AttemptRecord, error) {
	var (
		id             int64
		notificationID int64
		number         int16
		status         string
		class          *string
		code           *string
		message        *string
		providerCode   *string
		createdAt      time.Time
	)
	if err := row.Scan(&id, &notificationID, &number, &status, &class, &code, &message, &providerCode, &createdAt); err != nil {
		return ports.AttemptRecord{}, err
	}

	attempt := domain.Attempt{
		Number: int(number),
		At:     createdAt,
	}
	if class != nil {
		attempt.Class = domain.AttemptClass(*class)
	}
	if code != nil {
		attempt.Code = domain.ErrorCode(*code)
	}
	if message != nil {
		attempt.Message = *message
	}
	if providerCode != nil {
		attempt.ProviderCode = *providerCode
	}

	return ports.AttemptRecord{
		ID:             id,
		NotificationID: domain.NotificationID(notificationID),
		Attempt:        attempt,
		Status:         ports.AttemptStatus(status),
		CreatedAt:      createdAt,
	}, nil
}

func nullableAttemptClass(class domain.AttemptClass) any {
	if class == "" {
		return nil
	}
	return string(class)
}
