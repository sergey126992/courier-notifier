package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sergey126992/courier-notifier/internal/ports"
)

// ContactRepository — контакты получателей.
type ContactRepository struct{}

var _ ports.ContactRepository = (*ContactRepository)(nil)

// NewContactRepository создаёт репозиторий контактов.
func NewContactRepository() *ContactRepository { return &ContactRepository{} }

// Find читает контакт получателя.
//
// Отсутствие контакта возвращает ErrNotFound: сценарий отправки превращает
// его в бизнес-причину без повтора. Email в тексте ошибки не появляется.
func (r *ContactRepository) Find(ctx context.Context, q ports.Querier, userID int64) (ports.ContactRecord, error) {
	if userID <= 0 {
		return ports.ContactRecord{}, fmt.Errorf("%w: идентификатор получателя", ports.ErrInvalidArgument)
	}

	var (
		user     int64
		email    string
		locale   string
		sourceID *string
		created  time.Time
		updated  time.Time
	)
	err := q.QueryRow(ctx, `SELECT user_id, email, locale, source_event_id, created_at, updated_at
		FROM recipient_contacts WHERE user_id = $1`, userID).
		Scan(&user, &email, &locale, &sourceID, &created, &updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.ContactRecord{}, fmt.Errorf("%w: контакт получателя", ports.ErrNotFound)
	}
	if err != nil {
		return ports.ContactRecord{}, fmt.Errorf("%w: чтение контакта", ports.ErrStorage)
	}

	return ports.ContactRecord{
		UserID:        user,
		Email:         email,
		Locale:        locale,
		SourceEventID: sourceID,
		CreatedAt:     created,
		UpdatedAt:     updated,
	}, nil
}

// Upsert обновляет единственную строку пользователя.
//
// Текст ошибки не содержит email: персональные данные не попадают в журнал.
func (r *ContactRepository) Upsert(ctx context.Context, q ports.Querier, record ports.ContactRecord) (ports.ContactRecord, error) {
	if record.UserID <= 0 || record.Email == "" || record.Locale == "" {
		return ports.ContactRecord{}, fmt.Errorf("%w: поля контакта", ports.ErrInvalidArgument)
	}

	var (
		userID        int64
		email         string
		locale        string
		sourceEventID *string
		createdAt     time.Time
		updatedAt     time.Time
	)
	err := q.QueryRow(ctx, `INSERT INTO recipient_contacts (user_id, email, locale, source_event_id)
		VALUES ($1, $2, $3, $4::uuid)
		ON CONFLICT (user_id) DO UPDATE
		SET email = EXCLUDED.email,
		    locale = EXCLUDED.locale,
		    source_event_id = EXCLUDED.source_event_id,
		    updated_at = now()
		RETURNING user_id, email, locale, source_event_id, created_at, updated_at`,
		record.UserID, record.Email, record.Locale, nullableStringPointer(record.SourceEventID),
	).Scan(&userID, &email, &locale, &sourceEventID, &createdAt, &updatedAt)
	if err != nil {
		// Причина базы может содержать значение email: наружу отдаётся
		// только безопасный текст без персональных данных.
		return ports.ContactRecord{}, fmt.Errorf("%w: сохранение контакта", ports.ErrStorage)
	}

	return ports.ContactRecord{
		UserID:        userID,
		Email:         email,
		Locale:        locale,
		SourceEventID: sourceEventID,
		CreatedAt:     createdAt,
		UpdatedAt:     updatedAt,
	}, nil
}
