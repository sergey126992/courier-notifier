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

const bindingColumns = `id, user_id, channel, address, verified_at, revoked_at, created_at, updated_at`

// ChannelBindingRepository — привязки каналов.
type ChannelBindingRepository struct{}

var _ ports.ChannelBindingRepository = (*ChannelBindingRepository)(nil)

// NewChannelBindingRepository создаёт репозиторий привязок.
func NewChannelBindingRepository() *ChannelBindingRepository { return &ChannelBindingRepository{} }

// Insert добавляет привязку; вторая активная привязка отклоняется базой.
func (r *ChannelBindingRepository) Insert(ctx context.Context, q ports.Querier, record ports.ChannelBindingRecord) (ports.ChannelBindingRecord, error) {
	row := q.QueryRow(ctx, `INSERT INTO channel_bindings (
			user_id, channel, address, verified_at, revoked_at
		) VALUES ($1, $2, $3, $4, $5)
		RETURNING `+bindingColumns,
		record.UserID, string(record.Channel), record.Address, record.VerifiedAt, record.RevokedAt,
	)
	saved, err := scanBinding(row)
	if err != nil {
		if isUniqueViolation(err) {
			return ports.ChannelBindingRecord{}, fmt.Errorf("%w: активная привязка канала", ports.ErrAlreadyExists)
		}
		return ports.ChannelBindingRecord{}, fmt.Errorf("%w: вставка привязки канала", ports.ErrStorage)
	}
	return saved, nil
}

// Verify отмечает привязку подтверждённой.
//
// Повторное подтверждение обновляет момент проверки; отозванная привязка
// подтверждению не подлежит.
func (r *ChannelBindingRepository) Verify(ctx context.Context, q ports.Querier, id int64, at time.Time) error {
	result, err := q.Exec(ctx, `UPDATE channel_bindings SET verified_at = $2, updated_at = now()
		WHERE id = $1 AND revoked_at IS NULL`, id, at)
	if err != nil {
		return fmt.Errorf("подтверждение привязки канала: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("%w: привязка канала", ports.ErrNotFound)
	}
	return nil
}

// Revoke отзывает активную привязку.
func (r *ChannelBindingRepository) Revoke(ctx context.Context, q ports.Querier, id int64, at time.Time) error {
	result, err := q.Exec(ctx, `UPDATE channel_bindings SET revoked_at = $2, updated_at = now()
		WHERE id = $1 AND revoked_at IS NULL`, id, at)
	if err != nil {
		return fmt.Errorf("отзыв привязки канала: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("%w: привязка канала", ports.ErrNotFound)
	}
	return nil
}

// FindActive читает действующую привязку пользователя.
func (r *ChannelBindingRepository) FindActive(ctx context.Context, q ports.Querier, userID int64, channel domain.Channel) (ports.ChannelBindingRecord, error) {
	row := q.QueryRow(ctx, `SELECT `+bindingColumns+` FROM channel_bindings
		WHERE user_id = $1 AND channel = $2 AND revoked_at IS NULL
		ORDER BY id DESC LIMIT 1`, userID, string(channel))
	record, err := scanBinding(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.ChannelBindingRecord{}, fmt.Errorf("%w: привязка канала", ports.ErrNotFound)
	}
	if err != nil {
		return ports.ChannelBindingRecord{}, fmt.Errorf("чтение привязки канала: %w", err)
	}
	return record, nil
}

// ListByUser читает все привязки получателя, свежие сначала.
func (r *ChannelBindingRepository) ListByUser(ctx context.Context, q ports.Querier, userID int64) ([]ports.ChannelBindingRecord, error) {
	rows, err := q.Query(ctx, `SELECT `+bindingColumns+` FROM channel_bindings
		WHERE user_id = $1 ORDER BY id DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("выборка привязок канала: %w", err)
	}
	defer rows.Close()

	bindings := make([]ports.ChannelBindingRecord, 0)
	for rows.Next() {
		binding, scanErr := scanBinding(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("чтение привязок канала: %w", scanErr)
		}
		bindings = append(bindings, binding)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("чтение привязок канала: %w", err)
	}

	return bindings, nil
}

func scanBinding(row ports.Row) (ports.ChannelBindingRecord, error) {
	var (
		id         int64
		userID     int64
		channel    string
		address    string
		verifiedAt *time.Time
		revokedAt  *time.Time
		createdAt  time.Time
		updatedAt  time.Time
	)
	if err := row.Scan(&id, &userID, &channel, &address, &verifiedAt, &revokedAt, &createdAt, &updatedAt); err != nil {
		return ports.ChannelBindingRecord{}, err
	}
	return ports.ChannelBindingRecord{
		ID:         id,
		UserID:     userID,
		Channel:    domain.Channel(channel),
		Address:    address,
		VerifiedAt: verifiedAt,
		RevokedAt:  revokedAt,
		CreatedAt:  createdAt,
		UpdatedAt:  updatedAt,
	}, nil
}
