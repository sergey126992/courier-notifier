package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Платформы устройства для push.
const (
	DevicePlatformAndroid = "android"
	DevicePlatformIOS     = "ios"
	DevicePlatformWeb     = "web"
)

// deviceTokenPattern проверяет форму токена устройства.
var deviceTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_\-:.]+$`)

// Длины токена устройства, допустимые сервисом.
const (
	deviceTokenMinLength = 20
	deviceTokenMaxLength = 512
	// deviceFingerprintLength — длина отпечатка токена в журнале.
	deviceFingerprintLength = 12
)

// ValidDevicePlatform сообщает, что платформа поддерживается.
func ValidDevicePlatform(platform string) bool {
	switch platform {
	case DevicePlatformAndroid, DevicePlatformIOS, DevicePlatformWeb:
		return true
	default:
		return false
	}
}

// FingerprintDeviceToken возвращает короткий отпечаток токена для журнала.
//
// Полный токен не логируется и наружу не отдаётся.
func FingerprintDeviceToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])[:deviceFingerprintLength]
}

// DeviceToken — токен устройства получателя.
type DeviceToken struct {
	// ID — идентификатор строки.
	ID int64
	// UserID — владелец устройства.
	UserID RecipientID
	// Token — полный токен: хранится только в своей таблице.
	Token string
	// Fingerprint — отпечаток для журнала.
	Fingerprint string
	// Platform — платформа устройства: android, ios или web.
	Platform string
	// Locale — язык приложения.
	Locale Locale
	// AppVersion — версия приложения.
	AppVersion string
	// LastSeenAt — момент последней регистрации.
	LastSeenAt time.Time
	// RevokedAt — момент отзыва; nil — токен действует.
	RevokedAt *time.Time
}

// NewDeviceToken проверяет поля регистрации и вычисляет отпечаток.
func NewDeviceToken(userID RecipientID, token, platform, locale, appVersion string, seenAt time.Time) (DeviceToken, error) {
	if !userID.Valid() {
		return DeviceToken{}, fmt.Errorf("%w: идентификатор получателя", ErrInvalidValue)
	}

	value := strings.TrimSpace(token)
	if len(value) < deviceTokenMinLength || len(value) > deviceTokenMaxLength || !deviceTokenPattern.MatchString(value) {
		return DeviceToken{}, fmt.Errorf("%w: токен устройства", ErrInvalidValue)
	}

	if !ValidDevicePlatform(platform) {
		return DeviceToken{}, fmt.Errorf("%w: платформа устройства %q", ErrInvalidValue, platform)
	}

	version := strings.TrimSpace(appVersion)
	if len(version) > 32 {
		return DeviceToken{}, fmt.Errorf("%w: версия приложения", ErrInvalidValue)
	}

	if seenAt.IsZero() {
		return DeviceToken{}, fmt.Errorf("%w: момент регистрации токена", ErrInvalidValue)
	}

	return DeviceToken{
		UserID:      userID,
		Token:       value,
		Fingerprint: FingerprintDeviceToken(value),
		Platform:    platform,
		Locale:      ResolveLocale(locale),
		AppVersion:  version,
		LastSeenAt:  seenAt,
	}, nil
}

// Active сообщает, что токен действует.
func (t DeviceToken) Active() bool { return t.RevokedAt == nil }
