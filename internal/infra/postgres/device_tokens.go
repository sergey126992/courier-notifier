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

//nolint:gosec // список колонок SQL, а не секрет
const deviceTokenColumns = `id, user_id, token, fingerprint, platform, locale,
	app_version, last_seen_at, revoked_at, created_at`

// DeviceTokenRepository — токены устройств на явном SQL.
type DeviceTokenRepository struct{}

var _ ports.DeviceTokenRepository = (*DeviceTokenRepository)(nil)

// NewDeviceTokenRepository создаёт репозиторий токенов устройств.
func NewDeviceTokenRepository() *DeviceTokenRepository { return &DeviceTokenRepository{} }

// Upsert регистрирует токен или обновляет существующую строку.
//
// Повторная регистрация не создаёт дубль, а ранее отозванный токен
// снова становится активным: устройство опять сообщило о себе.
func (r *DeviceTokenRepository) Upsert(ctx context.Context, q ports.Querier, token domain.DeviceToken) (domain.DeviceToken, bool, error) {
	existing, err := r.findByToken(ctx, q, token.Token)
	switch {
	case err == nil:
		row := q.QueryRow(ctx, `UPDATE device_tokens SET
				user_id = $2, platform = $3, locale = $4, app_version = $5,
				last_seen_at = $6, revoked_at = NULL, updated_at = now()
			WHERE id = $1
			RETURNING `+deviceTokenColumns,
			existing.ID, token.UserID.Int64(), token.Platform, nullableString(token.Locale.String()),
			nullableString(token.AppVersion), token.LastSeenAt)

		saved, scanErr := scanDeviceToken(row)
		if scanErr != nil {
			return domain.DeviceToken{}, false, fmt.Errorf("обновление токена устройства: %w", scanErr)
		}
		return saved, false, nil

	case !errors.Is(err, ports.ErrNotFound):
		return domain.DeviceToken{}, false, err
	}

	row := q.QueryRow(ctx, `INSERT INTO device_tokens (
			user_id, token, fingerprint, platform, locale, app_version, last_seen_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING `+deviceTokenColumns,
		token.UserID.Int64(), token.Token, token.Fingerprint, token.Platform,
		nullableString(token.Locale.String()), nullableString(token.AppVersion), token.LastSeenAt)

	saved, err := scanDeviceToken(row)
	if err != nil {
		if isUniqueViolation(err) {
			return domain.DeviceToken{}, false, fmt.Errorf("%w: токен устройства", ports.ErrAlreadyExists)
		}
		return domain.DeviceToken{}, false, fmt.Errorf("регистрация токена устройства: %w", err)
	}

	return saved, true, nil
}

// RevokeByToken отзывает токен; повторный отзыв второго эффекта не даёт.
func (r *DeviceTokenRepository) RevokeByToken(ctx context.Context, q ports.Querier, token string, at time.Time) (domain.DeviceToken, bool, error) {
	row := q.QueryRow(ctx, `UPDATE device_tokens SET revoked_at = $2, updated_at = now()
		WHERE token = $1 AND revoked_at IS NULL
		RETURNING `+deviceTokenColumns, token, at)

	revoked, err := scanDeviceToken(row)
	if err == nil {
		return revoked, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return domain.DeviceToken{}, false, fmt.Errorf("отзыв токена устройства: %w", err)
	}

	existing, findErr := r.findByToken(ctx, q, token)
	if findErr != nil {
		return domain.DeviceToken{}, false, findErr
	}

	return existing, true, nil
}

// ListActive читает действующие токены получателя.
func (r *DeviceTokenRepository) ListActive(ctx context.Context, q ports.Querier, userID domain.RecipientID) ([]domain.DeviceToken, error) {
	if !userID.Valid() {
		return nil, fmt.Errorf("%w: токен устройства", ports.ErrInvalidArgument)
	}

	rows, err := q.Query(ctx, `SELECT `+deviceTokenColumns+` FROM device_tokens
		WHERE user_id = $1 AND revoked_at IS NULL ORDER BY id`, userID.Int64())
	if err != nil {
		return nil, fmt.Errorf("выборка токенов устройств: %w", err)
	}
	defer rows.Close()

	tokens := make([]domain.DeviceToken, 0)
	for rows.Next() {
		token, scanErr := scanDeviceToken(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("чтение токенов устройств: %w", scanErr)
		}
		tokens = append(tokens, token)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("чтение токенов устройств: %w", err)
	}

	return tokens, nil
}

// RevokeByID отзывает токен по идентификатору строки.
func (r *DeviceTokenRepository) RevokeByID(ctx context.Context, q ports.Querier, id int64, at time.Time) (domain.DeviceToken, bool, error) {
	row := q.QueryRow(ctx, `UPDATE device_tokens SET revoked_at = $2, updated_at = now()
		WHERE id = $1 AND revoked_at IS NULL
		RETURNING `+deviceTokenColumns, id, at)

	revoked, err := scanDeviceToken(row)
	if err == nil {
		return revoked, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return domain.DeviceToken{}, false, fmt.Errorf("отзыв токена устройства: %w", err)
	}

	row = q.QueryRow(ctx, `SELECT `+deviceTokenColumns+` FROM device_tokens WHERE id = $1`, id)
	existing, findErr := scanDeviceToken(row)
	if errors.Is(findErr, pgx.ErrNoRows) {
		return domain.DeviceToken{}, false, fmt.Errorf("%w: токен устройства %d", ports.ErrNotFound, id)
	}
	if findErr != nil {
		return domain.DeviceToken{}, false, fmt.Errorf("чтение токена устройства: %w", findErr)
	}

	return existing, true, nil
}

// findByToken читает строку токена; отсутствие возвращает ErrNotFound.
func (r *DeviceTokenRepository) findByToken(ctx context.Context, q ports.Querier, token string) (domain.DeviceToken, error) {
	row := q.QueryRow(ctx, `SELECT `+deviceTokenColumns+` FROM device_tokens WHERE token = $1`, token)

	saved, err := scanDeviceToken(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DeviceToken{}, fmt.Errorf("%w: токен устройства", ports.ErrNotFound)
	}
	if err != nil {
		return domain.DeviceToken{}, fmt.Errorf("чтение токена устройства: %w", err)
	}

	return saved, nil
}

// scanDeviceToken читает строку токена устройства.
func scanDeviceToken(row ports.Row) (domain.DeviceToken, error) {
	var (
		id         int64
		userID     int64
		token      string
		fingerpr   string
		platform   string
		locale     *string
		appVersion *string
		lastSeenAt time.Time
		revokedAt  *time.Time
		createdAt  time.Time
	)

	if err := row.Scan(&id, &userID, &token, &fingerpr, &platform, &locale,
		&appVersion, &lastSeenAt, &revokedAt, &createdAt); err != nil {
		return domain.DeviceToken{}, err
	}

	localeValue := ""
	if locale != nil {
		localeValue = *locale
	}
	version := ""
	if appVersion != nil {
		version = *appVersion
	}

	return domain.DeviceToken{
		ID:          id,
		UserID:      domain.RecipientID(userID),
		Token:       token,
		Fingerprint: fingerpr,
		Platform:    platform,
		Locale:      domain.ResolveLocale(localeValue),
		AppVersion:  version,
		LastSeenAt:  lastSeenAt,
		RevokedAt:   revokedAt,
	}, nil
}
