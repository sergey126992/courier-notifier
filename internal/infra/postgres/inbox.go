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

// InboxRepository — обработанные входящие сообщения.
type InboxRepository struct{}

var _ ports.InboxRepository = (*InboxRepository)(nil)

// NewInboxRepository создаёт репозиторий Inbox.
func NewInboxRepository() *InboxRepository { return &InboxRepository{} }

// Register фиксирует принятое сообщение.
func (r *InboxRepository) Register(ctx context.Context, q ports.Querier, messageID, consumer, stream string, receivedAt time.Time) (bool, error) {
	if messageID == "" || consumer == "" || stream == "" {
		return false, fmt.Errorf("%w: поля входящего сообщения", ports.ErrInvalidArgument)
	}

	var id int64
	err := q.QueryRow(ctx, `INSERT INTO inbox_messages (message_id, consumer, stream, status, received_at)
		VALUES ($1::uuid, $2, $3, 'accepted', $4)
		ON CONFLICT (message_id, consumer) DO NOTHING
		RETURNING id`, messageID, consumer, stream, receivedAt).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("регистрация входящего сообщения: %w", err)
	}
	return true, nil
}

// Mark фиксирует терминальное состояние сообщения.
func (r *InboxRepository) Mark(ctx context.Context, q ports.Querier, messageID, consumer string, status domain.InboxStatus, errorCode string, processedAt time.Time) error {
	if !status.Valid() {
		return fmt.Errorf("%w: состояние входящего сообщения", ports.ErrInvalidArgument)
	}
	result, err := q.Exec(ctx, `UPDATE inbox_messages
		SET status = $3, error_code = $4, processed_at = $5
		WHERE message_id = $1::uuid AND consumer = $2`,
		messageID, consumer, string(status), nullableString(errorCode), processedAt)
	if err != nil {
		return fmt.Errorf("смена состояния входящего сообщения: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("%w: входящее сообщение", ports.ErrNotFound)
	}
	return nil
}

// DedupRepository — ключи дедупликации.
type DedupRepository struct{}

var _ ports.DedupRepository = (*DedupRepository)(nil)

// NewDedupRepository создаёт репозиторий дедупликации.
func NewDedupRepository() *DedupRepository { return &DedupRepository{} }

// Claim захватывает ключ дедупликации.
func (r *DedupRepository) Claim(ctx context.Context, q ports.Querier, eventID domain.EventID, recipientID domain.RecipientID, channel domain.Channel, notificationID *domain.NotificationID) (bool, error) {
	var id int64
	err := q.QueryRow(ctx, `INSERT INTO notification_dedup (event_id, recipient_id, channel, notification_id)
		VALUES ($1::uuid, $2, $3, $4)
		ON CONFLICT (event_id, recipient_id, channel) DO NOTHING
		RETURNING id`,
		string(eventID), recipientID.Int64(), string(channel), nullableNotificationID(notificationID)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("захват ключа дедупликации: %w", err)
	}
	return true, nil
}
