// Package channels содержит сценарии привязки каналов и токенов устройств:
// выпуск одноразовой ссылки Telegram, подтверждение и отвязку привязки,
// регистрацию и отзыв токенов устройств.
//
// Открытое значение токена привязки создаётся здесь и больше нигде не
// сохраняется: в базе лежит только хеш. Адрес привязки (`chat_id`) и токен
// устройства — персональные данные: они пишутся только в базу и не попадают
// ни в журнал, ни в тексты ошибок.
package channels

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// linkTokenBytes — длина открытого значения токена привязки в байтах.
const linkTokenBytes = 32

// LinkOptions — зависимости сценария привязки Telegram.
type LinkOptions struct {
	// Transactions — менеджер транзакций записи привязки.
	Transactions ports.TxBeginner
	// Queries — база для чтения состояния привязки.
	Queries ports.Querier
	// Tokens — одноразовые токены привязки.
	Tokens ports.TelegramLinkRepository
	// Bindings — привязки каналов.
	Bindings ports.ChannelBindingRepository
	// Clock — источник текущего времени.
	Clock ports.Clock
	// Enabled — канал Telegram включён в окружении.
	Enabled bool
	// BotUsername — имя бота для ссылки привязки.
	BotUsername string
	// TokenTTL — срок жизни одноразового токена.
	TokenTTL time.Duration
}

// LinkStart — выпущенная ссылка привязки.
type LinkStart struct {
	// DeepLink — ссылка на бота с одноразовым токеном.
	DeepLink string
	// ExpiresAt — момент истечения срока действия ссылки.
	ExpiresAt time.Time
}

// LinkService — сценарий привязки чата Telegram по одноразовой ссылке.
type LinkService struct {
	transactions ports.TxBeginner
	queries      ports.Querier
	tokens       ports.TelegramLinkRepository
	bindings     ports.ChannelBindingRepository
	clock        ports.Clock
	enabled      bool
	botUsername  string
	tokenTTL     time.Duration
}

// NewLinkService собирает сценарий привязки.
func NewLinkService(options LinkOptions) *LinkService {
	return &LinkService{
		transactions: options.Transactions,
		queries:      options.Queries,
		tokens:       options.Tokens,
		bindings:     options.Bindings,
		clock:        options.Clock,
		enabled:      options.Enabled,
		botUsername:  options.BotUsername,
		tokenTTL:     options.TokenTTL,
	}
}

// Start выпускает новый токен привязки и аннулирует прежний действующий.
//
// Повторный выпуск делает предыдущую ссылку недействительной: действующим
// считается только последний токен.
func (s *LinkService) Start(ctx context.Context, userID domain.RecipientID) (LinkStart, error) {
	if !s.enabled {
		return LinkStart{}, domain.ErrTelegramChannelDisabled
	}
	if !userID.Valid() {
		return LinkStart{}, fmt.Errorf("%w: идентификатор получателя", domain.ErrInvalidValue)
	}

	plain, err := newLinkToken()
	if err != nil {
		return LinkStart{}, err
	}

	expiresAt := s.clock.Now().Add(s.tokenTTL)
	token, err := domain.NewTelegramLinkToken(userID, domain.HashTelegramLinkToken(plain), expiresAt)
	if err != nil {
		return LinkStart{}, err
	}

	deepLink, err := domain.TelegramDeepLink(s.botUsername, plain)
	if err != nil {
		return LinkStart{}, err
	}

	err = app.WithinTransaction(ctx, s.transactions, func(ctx context.Context, tx ports.Tx) error {
		if deleteErr := s.tokens.DeleteUnused(ctx, tx, userID); deleteErr != nil {
			return deleteErr
		}
		_, insertErr := s.tokens.Insert(ctx, tx, token)
		return insertErr
	})
	if err != nil {
		return LinkStart{}, err
	}

	return LinkStart{DeepLink: deepLink, ExpiresAt: expiresAt}, nil
}

// Confirm подтверждает привязку по одноразовому токену.
//
// Подтверждение одноразовое: повторный вызов с тем же токеном отклоняется.
// Прежняя активная привязка с другим адресом отзывается, история сохраняется.
func (s *LinkService) Confirm(ctx context.Context, plain, chatID string) (ports.ChannelBindingRecord, error) {
	if !s.enabled {
		return ports.ChannelBindingRecord{}, domain.ErrTelegramChannelDisabled
	}

	address := strings.TrimSpace(chatID)
	if address == "" {
		return ports.ChannelBindingRecord{}, fmt.Errorf("%w: адрес привязки", domain.ErrInvalidValue)
	}

	now := s.clock.Now()

	var binding ports.ChannelBindingRecord

	err := app.WithinTransaction(ctx, s.transactions, func(ctx context.Context, tx ports.Tx) error {
		token, findErr := s.tokens.FindByHashLocked(ctx, tx, domain.HashTelegramLinkToken(strings.TrimSpace(plain)))
		if findErr != nil {
			if errors.Is(findErr, ports.ErrNotFound) {
				return domain.ErrTelegramLinkInvalid
			}
			return findErr
		}

		if token.Used() {
			return domain.ErrTelegramLinkInvalid
		}
		if token.Expired(now) {
			return domain.ErrTelegramLinkExpired
		}

		if markErr := s.tokens.MarkUsed(ctx, tx, token.ID, now); markErr != nil {
			return markErr
		}

		created, bindErr := s.bind(ctx, tx, token.UserID, address, now)
		if bindErr != nil {
			return bindErr
		}
		binding = created

		return nil
	})
	if err != nil {
		return ports.ChannelBindingRecord{}, err
	}

	return binding, nil
}

// Revoke отвязывает Telegram; строка привязки остаётся в истории.
func (s *LinkService) Revoke(ctx context.Context, userID domain.RecipientID) error {
	return app.WithinTransaction(ctx, s.transactions, func(ctx context.Context, tx ports.Tx) error {
		active, err := s.bindings.FindActive(ctx, tx, userID.Int64(), domain.ChannelTelegram)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return domain.ErrTelegramBindingAbsent
			}
			return err
		}

		return s.bindings.Revoke(ctx, tx, active.ID, s.clock.Now())
	})
}

// Bindings возвращает историю привязок получателя, свежие сначала.
func (s *LinkService) Bindings(ctx context.Context, userID domain.RecipientID) ([]ports.ChannelBindingRecord, error) {
	return s.bindings.ListByUser(ctx, s.queries, userID.Int64())
}

// Pending сообщает, что у получателя есть действующая ссылка привязки.
//
// Интерфейсу это нужно, чтобы показать ожидание подтверждения без адреса.
func (s *LinkService) Pending(ctx context.Context, userID domain.RecipientID) (bool, error) {
	return s.tokens.Pending(ctx, s.queries, userID, s.clock.Now())
}

// Binding возвращает активную привязку Telegram получателя.
func (s *LinkService) Binding(ctx context.Context, userID domain.RecipientID) (ports.ChannelBindingRecord, error) {
	return s.bindings.FindActive(ctx, s.queries, userID.Int64(), domain.ChannelTelegram)
}

// bind подтверждает привязку и заменяет прежнюю активную.
func (s *LinkService) bind(ctx context.Context, tx ports.Tx, userID domain.RecipientID, chatID string, now time.Time) (ports.ChannelBindingRecord, error) {
	active, err := s.bindings.FindActive(ctx, tx, userID.Int64(), domain.ChannelTelegram)
	switch {
	case err == nil && active.Address == chatID:
		// Адрес не изменился: привязка остаётся одна, обновляется только
		// момент подтверждения.
		if verifyErr := s.bindings.Verify(ctx, tx, active.ID, now); verifyErr != nil {
			return ports.ChannelBindingRecord{}, verifyErr
		}
		active.VerifiedAt = &now
		active.UpdatedAt = now

		return active, nil

	case err == nil:
		// Смена адреса: прежняя строка остаётся в истории с моментом отзыва.
		if revokeErr := s.bindings.Revoke(ctx, tx, active.ID, now); revokeErr != nil {
			return ports.ChannelBindingRecord{}, revokeErr
		}

	case !errors.Is(err, ports.ErrNotFound):
		return ports.ChannelBindingRecord{}, err
	}

	return s.bindings.Insert(ctx, tx, ports.ChannelBindingRecord{
		UserID:     userID.Int64(),
		Channel:    domain.ChannelTelegram,
		Address:    chatID,
		VerifiedAt: &now,
	})
}

// newLinkToken создаёт открытое значение одноразового токена.
func newLinkToken() (string, error) {
	buffer := make([]byte, linkTokenBytes)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("выпуск токена привязки: %w", err)
	}

	return hex.EncodeToString(buffer), nil
}
