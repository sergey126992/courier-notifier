package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// PushRepository — журнал тестового push на явном SQL.
//
// Строки только добавляются: отправленное сообщение не переписывается.
type PushRepository struct{}

var _ ports.PushRepository = (*PushRepository)(nil)

// NewPushRepository создаёт репозиторий журнала push.
func NewPushRepository() *PushRepository { return &PushRepository{} }

// Insert добавляет сообщение в журнал push.
func (r *PushRepository) Insert(ctx context.Context, q ports.Querier, record ports.PushRecord) (ports.PushRecord, error) {
	if record.RecipientID.Int64() <= 0 || record.Template == "" || record.Body == "" {
		return ports.PushRecord{}, fmt.Errorf("%w: поля сообщения push", ports.ErrInvalidArgument)
	}

	var (
		id             int64
		notificationID *int64
		recipientID    int64
		template       string
		body           string
		sentAt         *time.Time
		createdAt      time.Time
	)
	err := q.QueryRow(ctx, `INSERT INTO push_messages (notification_id, recipient_id, template, body, sent_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, notification_id, recipient_id, template, body, sent_at, created_at`,
		nullableNotificationID(record.NotificationID),
		record.RecipientID.Int64(),
		string(record.Template),
		record.Body,
		record.SentAt,
	).Scan(&id, &notificationID, &recipientID, &template, &body, &sentAt, &createdAt)
	if err != nil {
		return ports.PushRecord{}, fmt.Errorf("вставка сообщения push: %w", err)
	}

	var reference *domain.NotificationID
	if notificationID != nil {
		value := domain.NotificationID(*notificationID)
		reference = &value
	}

	return ports.PushRecord{
		ID:             id,
		NotificationID: reference,
		RecipientID:    domain.RecipientID(recipientID),
		Template:       domain.Template(template),
		Body:           body,
		SentAt:         sentAt,
		CreatedAt:      createdAt,
	}, nil
}

// List читает страницу журнала push по идентификатору вниз.
//
// Адресов и токенов устройств в журнале нет: только идентификаторы, шаблон,
// тело и момент отправки.
func (r *PushRepository) List(ctx context.Context, q ports.Querier, beforeID *int64, limit int) ([]ports.PushRecord, error) {
	if limit <= 0 {
		limit = 50
	}

	var before any
	if beforeID != nil {
		before = *beforeID
	}

	rows, err := q.Query(ctx, `SELECT id, notification_id, recipient_id, template, body, sent_at, created_at
		FROM push_messages
		WHERE ($1::bigint IS NULL OR id < $1)
		ORDER BY id DESC
		LIMIT $2`, before, limit)
	if err != nil {
		return nil, fmt.Errorf("выборка журнала push: %w", err)
	}
	defer rows.Close()

	messages := make([]ports.PushRecord, 0)
	for rows.Next() {
		var (
			id             int64
			notificationID *int64
			recipientID    int64
			template       string
			body           string
			sentAt         *time.Time
			createdAt      time.Time
		)
		if err := rows.Scan(&id, &notificationID, &recipientID, &template, &body, &sentAt, &createdAt); err != nil {
			return nil, fmt.Errorf("чтение журнала push: %w", err)
		}

		var reference *domain.NotificationID
		if notificationID != nil {
			value := domain.NotificationID(*notificationID)
			reference = &value
		}

		messages = append(messages, ports.PushRecord{
			ID:             id,
			NotificationID: reference,
			RecipientID:    domain.RecipientID(recipientID),
			Template:       domain.Template(template),
			Body:           body,
			SentAt:         sentAt,
			CreatedAt:      createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("чтение журнала push: %w", err)
	}

	return messages, nil
}
