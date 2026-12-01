package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNewDeviceToken(t *testing.T) {
	t.Parallel()

	seenAt := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)
	token := "device-token-abcdefghij-123"

	device, err := NewDeviceToken(RecipientID(10), token, DevicePlatformAndroid, "RU", "1.2.3", seenAt)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if device.Fingerprint == "" || device.Fingerprint == token {
		t.Errorf("отпечаток токена = %q", device.Fingerprint)
	}
	if strings.Contains(device.Fingerprint, "abcdefghij") {
		t.Error("в отпечатке виден фрагмент токена")
	}
	if device.Locale != LocaleRU || !device.Active() {
		t.Errorf("токен заполнен неверно: %+v", device)
	}

	revoked := seenAt
	device.RevokedAt = &revoked
	if device.Active() {
		t.Error("отозванный токен не должен быть действующим")
	}

	cases := []struct {
		name     string
		token    string
		platform string
		version  string
	}{
		{name: "короткий токен", token: "short", platform: DevicePlatformIOS},
		{name: "неизвестная платформа", token: token, platform: "desktop"},
		{name: "длинная версия", token: token, platform: DevicePlatformWeb, version: strings.Repeat("9", 40)},
		{name: "пробелы в токене", token: "device token with spaces abc", platform: DevicePlatformWeb},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := NewDeviceToken(RecipientID(10), testCase.token, testCase.platform, "ru", testCase.version, seenAt)
			if !errors.Is(err, ErrInvalidValue) {
				t.Errorf("ожидалась ошибка значения, получено %v", err)
			}
		})
	}

	if _, err := NewDeviceToken(RecipientID(0), token, DevicePlatformIOS, "ru", "", seenAt); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("нулевой получатель должен отклоняться: %v", err)
	}
	if _, err := NewDeviceToken(RecipientID(10), token, DevicePlatformIOS, "ru", "", time.Time{}); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("нулевой момент регистрации должен отклоняться: %v", err)
	}
}
