package channels

import (
	"context"
	"errors"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// DeviceTokenView — состояние токена устройства без самого токена.
//
// Наружу отдаётся только отпечаток: полный токен не возвращается ни в ответе,
// ни в журнале.
type DeviceTokenView struct {
	// ID — идентификатор строки.
	ID int64
	// UserID — владелец устройства.
	UserID domain.RecipientID
	// Fingerprint — отпечаток токена.
	Fingerprint string
	// Platform — платформа устройства.
	Platform string
	// Locale — язык приложения.
	Locale domain.Locale
	// AppVersion — версия приложения.
	AppVersion string
	// LastSeenAt — момент последней регистрации.
	LastSeenAt time.Time
	// RevokedAt — момент отзыва; nil — токен действует.
	RevokedAt *time.Time
}

// NewDeviceTokenView собирает представление токена без его значения.
func NewDeviceTokenView(token domain.DeviceToken) DeviceTokenView {
	return DeviceTokenView{
		ID:          token.ID,
		UserID:      token.UserID,
		Fingerprint: token.Fingerprint,
		Platform:    token.Platform,
		Locale:      token.Locale,
		AppVersion:  token.AppVersion,
		LastSeenAt:  token.LastSeenAt,
		RevokedAt:   token.RevokedAt,
	}
}

// DeviceInput — поля регистрации токена устройства.
type DeviceInput struct {
	// UserID — владелец устройства.
	UserID domain.RecipientID
	// Token — полный токен.
	Token string
	// Platform — android, ios или web.
	Platform string
	// Locale — язык приложения.
	Locale string
	// AppVersion — версия приложения.
	AppVersion string
}

// DeviceOptions — зависимости сценария токенов устройств.
type DeviceOptions struct {
	// Transactions — менеджер транзакций записи токена.
	Transactions ports.TxBeginner
	// Tokens — хранилище токенов.
	Tokens ports.DeviceTokenRepository
	// Clock — источник текущего времени.
	Clock ports.Clock
}

// DeviceService — регистрация и отзыв токенов устройств.
type DeviceService struct {
	transactions ports.TxBeginner
	tokens       ports.DeviceTokenRepository
	clock        ports.Clock
}

// NewDeviceService собирает сценарий токенов устройств.
func NewDeviceService(options DeviceOptions) *DeviceService {
	return &DeviceService{
		transactions: options.Transactions,
		tokens:       options.Tokens,
		clock:        options.Clock,
	}
}

// Register регистрирует токен или обновляет существующую строку.
//
// Повторная регистрация не создаёт дубль; ранее отозванный токен снова
// становится активным. Возвращается строка без признака «создана» наружу:
// в ответе API токен не показывается.
func (s *DeviceService) Register(ctx context.Context, input DeviceInput) (DeviceTokenView, bool, error) {
	token, err := domain.NewDeviceToken(input.UserID, input.Token, input.Platform, input.Locale, input.AppVersion, s.clock.Now())
	if err != nil {
		return DeviceTokenView{}, false, domain.WrapError(domain.ErrDeviceTokenInvalid, err)
	}

	var (
		saved   domain.DeviceToken
		created bool
	)

	err = app.WithinTransaction(ctx, s.transactions, func(ctx context.Context, tx ports.Tx) error {
		value, isNew, upsertErr := s.tokens.Upsert(ctx, tx, token)
		if upsertErr != nil {
			return upsertErr
		}
		saved = value
		created = isNew

		return nil
	})
	if err != nil {
		return DeviceTokenView{}, false, err
	}

	return NewDeviceTokenView(saved), created, nil
}

// RevokeByID отзывает токен по идентификатору строки.
//
// Идемпотентен: повторный отзыв даёт признак «уже отозван», неизвестный
// идентификатор — бизнес-причину DEVICE_TOKEN_UNKNOWN.
func (s *DeviceService) RevokeByID(ctx context.Context, id int64) (DeviceTokenView, bool, error) {
	var (
		revoked domain.DeviceToken
		already bool
	)

	err := app.WithinTransaction(ctx, s.transactions, func(ctx context.Context, tx ports.Tx) error {
		value, wasRevoked, revokeErr := s.tokens.RevokeByID(ctx, tx, id, s.clock.Now())
		if revokeErr != nil {
			if errors.Is(revokeErr, ports.ErrNotFound) {
				return domain.ErrDeviceTokenUnknown
			}
			return revokeErr
		}
		revoked = value
		already = wasRevoked

		return nil
	})
	if err != nil {
		return DeviceTokenView{}, false, err
	}

	return NewDeviceTokenView(revoked), already, nil
}

// Revoke отзывает токен идемпотентно.
//
// Повторный отзыв второго эффекта не даёт; неизвестный токен даёт
// бизнес-причину DEVICE_TOKEN_UNKNOWN.
func (s *DeviceService) Revoke(ctx context.Context, rawToken string) (DeviceTokenView, bool, error) {
	var (
		revoked domain.DeviceToken
		already bool
	)

	err := app.WithinTransaction(ctx, s.transactions, func(ctx context.Context, tx ports.Tx) error {
		value, wasRevoked, revokeErr := s.tokens.RevokeByToken(ctx, tx, rawToken, s.clock.Now())
		if revokeErr != nil {
			if errors.Is(revokeErr, ports.ErrNotFound) {
				return domain.ErrDeviceTokenUnknown
			}
			return revokeErr
		}
		revoked = value
		already = wasRevoked

		return nil
	})
	if err != nil {
		return DeviceTokenView{}, false, err
	}

	return NewDeviceTokenView(revoked), already, nil
}
