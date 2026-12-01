package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

const preferenceColumns = `id, user_id, event_type, channels, quiet_hours, locale,
	critical_override, created_at, updated_at`

// PreferenceRepository — настройки получателя на явном SQL.
type PreferenceRepository struct {
	defaultTimezone string
}

var _ ports.PreferenceRepository = (*PreferenceRepository)(nil)

// NewPreferenceRepository создаёт репозиторий настроек.
//
// Таймзона по умолчанию нужна чтению: устаревшее или испорченное окно
// тихих часов не роняет выдачу настроек, а заменяется этой таймзоной.
func NewPreferenceRepository(defaultTimezone string) *PreferenceRepository {
	return &PreferenceRepository{defaultTimezone: defaultTimezone}
}

// Find читает настройку пары «получатель — тип события».
func (r *PreferenceRepository) Find(ctx context.Context, q ports.Querier, recipientID domain.RecipientID, eventType domain.EventType) (domain.Preference, error) {
	if !recipientID.Valid() || !eventType.Valid() {
		return domain.Preference{}, fmt.Errorf("%w: настройка получателя", ports.ErrInvalidArgument)
	}

	row := q.QueryRow(ctx, `SELECT `+preferenceColumns+` FROM notification_preferences
		WHERE user_id = $1 AND event_type = $2`, recipientID.Int64(), string(eventType))

	preference, err := r.scanPreference(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Preference{}, fmt.Errorf("%w: настройка %s", ports.ErrNotFound, eventType)
	}
	if err != nil {
		return domain.Preference{}, fmt.Errorf("чтение настройки получателя: %w", err)
	}

	return preference, nil
}

// ListByUser читает все сохранённые настройки получателя.
func (r *PreferenceRepository) ListByUser(ctx context.Context, q ports.Querier, recipientID domain.RecipientID) ([]domain.Preference, error) {
	if !recipientID.Valid() {
		return nil, fmt.Errorf("%w: настройка получателя", ports.ErrInvalidArgument)
	}

	rows, err := q.Query(ctx, `SELECT `+preferenceColumns+` FROM notification_preferences
		WHERE user_id = $1 ORDER BY id`, recipientID.Int64())
	if err != nil {
		return nil, fmt.Errorf("выборка настроек получателя: %w", err)
	}
	defer rows.Close()

	preferences := make([]domain.Preference, 0)
	for rows.Next() {
		preference, scanErr := r.scanPreference(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("чтение настроек получателя: %w", scanErr)
		}
		preferences = append(preferences, preference)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("чтение настроек получателя: %w", err)
	}

	return preferences, nil
}

// Upsert сохраняет строку настройки целиком.
//
// Ключ «получатель — тип события» уникален, поэтому повторное сохранение
// обновляет строку, а не создаёт вторую.
func (r *PreferenceRepository) Upsert(ctx context.Context, q ports.Querier, preference domain.Preference) (domain.Preference, error) {
	if !preference.RecipientID.Valid() || !preference.EventType.Valid() {
		return domain.Preference{}, fmt.Errorf("%w: настройка получателя", ports.ErrInvalidArgument)
	}

	channels, err := json.Marshal(channelValues(preference.Channels))
	if err != nil {
		return domain.Preference{}, fmt.Errorf("сохранение настройки: %w", err)
	}

	quietHours, err := quietHoursValue(preference.QuietHours)
	if err != nil {
		return domain.Preference{}, fmt.Errorf("сохранение настройки: %w", err)
	}

	row := q.QueryRow(ctx, `INSERT INTO notification_preferences (
			user_id, event_type, channels, quiet_hours, locale, critical_override
		) VALUES ($1, $2, $3::jsonb, $4::jsonb, $5, $6)
		ON CONFLICT ON CONSTRAINT notification_preferences_user_event_unique DO UPDATE SET
			channels = EXCLUDED.channels,
			quiet_hours = EXCLUDED.quiet_hours,
			locale = EXCLUDED.locale,
			critical_override = EXCLUDED.critical_override,
			updated_at = now()
		RETURNING `+preferenceColumns,
		preference.RecipientID.Int64(),
		string(preference.EventType),
		string(channels),
		quietHours,
		preference.Locale.String(),
		preference.Critical,
	)

	saved, err := r.scanPreference(row)
	if err != nil {
		return domain.Preference{}, fmt.Errorf("сохранение настройки получателя: %w", err)
	}

	return saved, nil
}

// Delete сбрасывает строку к значению матрицы; отсутствие строки не ошибка.
func (r *PreferenceRepository) Delete(ctx context.Context, q ports.Querier, recipientID domain.RecipientID, eventType domain.EventType) error {
	if !recipientID.Valid() || !eventType.Valid() {
		return fmt.Errorf("%w: настройка получателя", ports.ErrInvalidArgument)
	}

	if _, err := q.Exec(ctx, `DELETE FROM notification_preferences
		WHERE user_id = $1 AND event_type = $2`, recipientID.Int64(), string(eventType)); err != nil {
		return fmt.Errorf("сброс настройки получателя: %w", err)
	}

	return nil
}

// scanPreference читает строку настройки и разбирает её форму.
func (r *PreferenceRepository) scanPreference(row ports.Row) (domain.Preference, error) {
	var (
		id         int64
		userID     int64
		eventType  string
		channels   []byte
		quietHours []byte
		locale     string
		critical   bool
		createdAt  time.Time
		updatedAt  time.Time
	)

	if err := row.Scan(&id, &userID, &eventType, &channels, &quietHours, &locale,
		&critical, &createdAt, &updatedAt); err != nil {
		return domain.Preference{}, err
	}

	set, err := domain.ParseStoredChannels(channels)
	if err != nil {
		return domain.Preference{}, fmt.Errorf("%w: набор каналов настройки", ports.ErrStorage)
	}

	return domain.Preference{
		RecipientID: domain.RecipientID(userID),
		EventType:   domain.EventType(eventType),
		Channels:    set,
		QuietHours:  r.storedQuietHours(quietHours),
		Locale:      domain.ResolveLocale(locale),
		Critical:    critical,
	}, nil
}

// storedQuietHours разбирает сохранённое окно тихих часов.
func (r *PreferenceRepository) storedQuietHours(raw []byte) *domain.QuietHours {
	if len(raw) == 0 {
		return nil
	}

	var values struct {
		From     string `json:"from"`
		To       string `json:"to"`
		Timezone string `json:"timezone"`
	}
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil
	}

	return domain.QuietHoursFromStored(values.From, values.To, values.Timezone, r.defaultTimezone)
}

// channelValues переводит каналы в значения jsonb-массива.
func channelValues(channels []domain.Channel) []string {
	values := make([]string, 0, len(channels))
	for _, channel := range channels {
		values = append(values, channel.String())
	}
	return values
}

// quietHoursValue переводит окно в значение jsonb-объекта.
func quietHoursValue(quietHours *domain.QuietHours) (any, error) {
	if quietHours == nil {
		return nil, nil
	}

	encoded, err := json.Marshal(map[string]string{
		"from":     quietHours.From(),
		"to":       quietHours.To(),
		"timezone": quietHours.Timezone(),
	})
	if err != nil {
		return nil, err
	}

	return string(encoded), nil
}
