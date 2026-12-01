package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Тексты ответов бота: без персональных данных и токенов.
const (
	// TelegramLinkHint — подсказка, когда действующего токена нет.
	TelegramLinkHint = "Чтобы привязать чат, откройте настройки уведомлений и перейдите по ссылке из них."
	// TelegramLinkExpired — ответ на истёкшую ссылку привязки.
	TelegramLinkExpired = "Ссылка привязки истекла. Выпустите новую в настройках уведомлений."
	// TelegramLinked — подтверждение успешной привязки.
	TelegramLinked = "Чат привязан: уведомления будут приходить сюда."
)

// DefaultTelegramMessageLimit — предел длины сообщения бота по умолчанию.
const DefaultTelegramMessageLimit = 4096

// telegramStartPattern разбирает команду `/start` с необязательным токеном.
var telegramStartPattern = regexp.MustCompile(`^/start(?:@[A-Za-z0-9_]+)?(?:\s+(\S+))?\s*$`)

// ParseStartCommand разбирает текст сообщения бота.
//
// Возвращает false, если это не команда `/start`; пустая строка — команда
// без токена привязки.
func ParseStartCommand(text string) (string, bool) {
	matches := telegramStartPattern.FindStringSubmatch(strings.TrimSpace(text))
	if matches == nil {
		return "", false
	}

	return strings.TrimSpace(matches[1]), true
}

// telegramLinkHashPattern проверяет форму хеша одноразового токена.
var telegramLinkHashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// HashTelegramLinkToken возвращает SHA-256-хеш открытого значения токена.
//
// Открытое значение не сохраняется ни в базе, ни в журнале.
func HashTelegramLinkToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

// TelegramLinkToken — сохранённый одноразовый токен привязки.
type TelegramLinkToken struct {
	// ID — идентификатор строки.
	ID int64
	// UserID — получатель, которому выпущена ссылка.
	UserID RecipientID
	// TokenHash — хеш открытого значения.
	TokenHash string
	// ExpiresAt — момент истечения срока действия.
	ExpiresAt time.Time
	// UsedAt — момент подтверждения; nil — токен ещё не использован.
	UsedAt *time.Time
	// CreatedAt — момент выпуска.
	CreatedAt time.Time
}

// NewTelegramLinkToken проверяет и создаёт токен привязки.
func NewTelegramLinkToken(userID RecipientID, tokenHash string, expiresAt time.Time) (TelegramLinkToken, error) {
	if !userID.Valid() {
		return TelegramLinkToken{}, fmt.Errorf("%w: идентификатор получателя", ErrInvalidValue)
	}
	if !telegramLinkHashPattern.MatchString(tokenHash) {
		return TelegramLinkToken{}, fmt.Errorf("%w: хеш токена привязки", ErrInvalidValue)
	}
	if expiresAt.IsZero() {
		return TelegramLinkToken{}, fmt.Errorf("%w: срок действия токена", ErrInvalidValue)
	}

	return TelegramLinkToken{UserID: userID, TokenHash: tokenHash, ExpiresAt: expiresAt}, nil
}

// Used сообщает, что токен уже подтверждён.
func (t TelegramLinkToken) Used() bool { return t.UsedAt != nil }

// Expired сообщает, что срок действия токена истёк.
func (t TelegramLinkToken) Expired(now time.Time) bool {
	return t.ExpiresAt.IsZero() || !t.ExpiresAt.After(now)
}

// TelegramDeepLink собирает ссылку на бота с одноразовым токеном.
//
// Имя бота приходит из конфигурации; без него ссылка недостижима.
func TelegramDeepLink(botUsername, token string) (string, error) {
	username := strings.TrimPrefix(strings.TrimSpace(botUsername), "@")
	if username == "" {
		return "", fmt.Errorf("%w: имя бота Telegram", ErrInvalidValue)
	}
	if strings.TrimSpace(token) == "" {
		return "", fmt.Errorf("%w: токен привязки", ErrInvalidValue)
	}

	return "https://t.me/" + username + "?start=" + token, nil
}
