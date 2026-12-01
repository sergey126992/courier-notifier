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

const telegramLinkColumns = `id, user_id, token_hash, expires_at, used_at, created_at`

// TelegramLinkRepository — одноразовые токены привязки Telegram.
type TelegramLinkRepository struct{}

var _ ports.TelegramLinkRepository = (*TelegramLinkRepository)(nil)

// NewTelegramLinkRepository создаёт репозиторий токенов привязки.
func NewTelegramLinkRepository() *TelegramLinkRepository { return &TelegramLinkRepository{} }

// Insert сохраняет новый токен привязки.
func (r *TelegramLinkRepository) Insert(ctx context.Context, q ports.Querier, token domain.TelegramLinkToken) (domain.TelegramLinkToken, error) {
	row := q.QueryRow(ctx, `INSERT INTO telegram_link_tokens (user_id, token_hash, expires_at)
		VALUES ($1, $2, $3)
		RETURNING `+telegramLinkColumns,
		token.UserID.Int64(), token.TokenHash, token.ExpiresAt)

	saved, err := scanTelegramLink(row)
	if err != nil {
		if isUniqueViolation(err) {
			return domain.TelegramLinkToken{}, fmt.Errorf("%w: токен привязки", ports.ErrAlreadyExists)
		}
		return domain.TelegramLinkToken{}, fmt.Errorf("сохранение токена привязки: %w", err)
	}

	return saved, nil
}

// DeleteUnused аннулирует прежние неиспользованные токены получателя.
//
// Действующим считается только последний выпущенный токен: иначе по одной
// ссылке можно было бы подтвердить привязку дважды.
func (r *TelegramLinkRepository) DeleteUnused(ctx context.Context, q ports.Querier, userID domain.RecipientID) error {
	if _, err := q.Exec(ctx, `DELETE FROM telegram_link_tokens
		WHERE user_id = $1 AND used_at IS NULL`, userID.Int64()); err != nil {
		return fmt.Errorf("аннулирование прежних токенов привязки: %w", err)
	}

	return nil
}

// FindByHashLocked читает токен по хешу под блокировкой строки.
func (r *TelegramLinkRepository) FindByHashLocked(ctx context.Context, q ports.Querier, tokenHash string) (domain.TelegramLinkToken, error) {
	row := q.QueryRow(ctx, `SELECT `+telegramLinkColumns+` FROM telegram_link_tokens
		WHERE token_hash = $1 FOR UPDATE`, tokenHash)

	token, err := scanTelegramLink(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.TelegramLinkToken{}, fmt.Errorf("%w: токен привязки", ports.ErrNotFound)
	}
	if err != nil {
		return domain.TelegramLinkToken{}, fmt.Errorf("чтение токена привязки: %w", err)
	}

	return token, nil
}

// Pending сообщает, что у получателя есть действующий неиспользованный токен.
func (r *TelegramLinkRepository) Pending(ctx context.Context, q ports.Querier, userID domain.RecipientID, now time.Time) (bool, error) {
	var exists bool
	err := q.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM telegram_link_tokens
			WHERE user_id = $1 AND used_at IS NULL AND expires_at > $2
		)`, userID.Int64(), now).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("проверка действующего токена привязки: %w", err)
	}

	return exists, nil
}

// MarkUsed фиксирует одноразовое подтверждение токена.
func (r *TelegramLinkRepository) MarkUsed(ctx context.Context, q ports.Querier, id int64, at time.Time) error {
	result, err := q.Exec(ctx, `UPDATE telegram_link_tokens SET used_at = $2
		WHERE id = $1 AND used_at IS NULL`, id, at)
	if err != nil {
		return fmt.Errorf("подтверждение токена привязки: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("%w: токен привязки %d", ports.ErrStateConflict, id)
	}

	return nil
}

// scanTelegramLink читает строку токена привязки.
func scanTelegramLink(row ports.Row) (domain.TelegramLinkToken, error) {
	var (
		id        int64
		userID    int64
		tokenHash string
		expiresAt time.Time
		usedAt    *time.Time
		createdAt time.Time
	)

	if err := row.Scan(&id, &userID, &tokenHash, &expiresAt, &usedAt, &createdAt); err != nil {
		return domain.TelegramLinkToken{}, err
	}

	return domain.TelegramLinkToken{
		ID:        id,
		UserID:    domain.RecipientID(userID),
		TokenHash: tokenHash,
		ExpiresAt: expiresAt,
		UsedAt:    usedAt,
		CreatedAt: createdAt,
	}, nil
}
