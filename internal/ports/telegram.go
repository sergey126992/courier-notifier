package ports

import (
	"context"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
)

// TelegramLinkRepository — одноразовые токены привязки Telegram.
//
// В базе хранится только хеш открытого значения: утёкшая база не даёт
// возможности привязать чужой чат.
type TelegramLinkRepository interface {
	// Insert сохраняет новый токен привязки.
	Insert(ctx context.Context, q Querier, token domain.TelegramLinkToken) (domain.TelegramLinkToken, error)
	// DeleteUnused аннулирует прежние неиспользованные токены получателя.
	DeleteUnused(ctx context.Context, q Querier, userID domain.RecipientID) error
	// FindByHashLocked читает токен по хешу под блокировкой строки;
	// отсутствие возвращает ErrNotFound.
	FindByHashLocked(ctx context.Context, q Querier, tokenHash string) (domain.TelegramLinkToken, error)
	// MarkUsed фиксирует одноразовое подтверждение токена.
	MarkUsed(ctx context.Context, q Querier, id int64, at time.Time) error
	// Pending сообщает, что у получателя есть действующий неиспользованный токен.
	Pending(ctx context.Context, q Querier, userID domain.RecipientID, now time.Time) (bool, error)
}

// DeviceTokenRepository — токены устройств для push.
type DeviceTokenRepository interface {
	// Upsert регистрирует токен или обновляет существующую строку.
	//
	// Возвращает строку и признак «создана новая»; ранее отозванный токен
	// снова становится активным.
	Upsert(ctx context.Context, q Querier, token domain.DeviceToken) (domain.DeviceToken, bool, error)
	// RevokeByToken отзывает токен; возвращает строку и признак «уже отозван».
	RevokeByToken(ctx context.Context, q Querier, token string, at time.Time) (domain.DeviceToken, bool, error)
	// ListActive читает действующие токены получателя в порядке регистрации.
	ListActive(ctx context.Context, q Querier, userID domain.RecipientID) ([]domain.DeviceToken, error)
	// RevokeByID отзывает токен по идентификатору строки.
	RevokeByID(ctx context.Context, q Querier, id int64, at time.Time) (domain.DeviceToken, bool, error)
}

// BotInfo — сведения о боте Telegram без секретов.
type BotInfo struct {
	// Username — имя бота без символа «@».
	Username string
}

// TelegramBot — контракт Bot API: приём апдейтов и отправка сообщений.
//
// Сеть скрыта за контрактом: рабочий клиент ходит в Bot API, фейковый
// используется в тестах и демонстрации.
type TelegramBot interface {
	// GetUpdates читает апдейты начиная со смещения offset.
	GetUpdates(ctx context.Context, offset *int64, limit, timeoutSeconds int) ([]BotUpdate, error)
	// SendMessage отправляет текстовое сообщение в чат.
	SendMessage(ctx context.Context, chatID, text string) error
	// GetMe возвращает сведения о боте для самопроверки.
	GetMe(ctx context.Context) (BotInfo, error)
}

// BotUpdate — апдейт бота в разобранном виде.
type BotUpdate struct {
	// UpdateID — идентификатор апдейта; смещение следующего запроса на единицу больше.
	UpdateID int64
	// ChatID — чат, из которого пришло сообщение.
	ChatID string
	// Text — текст сообщения.
	Text string
}
