package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestHashTelegramLinkToken(t *testing.T) {
	t.Parallel()

	hash := HashTelegramLinkToken("secret-value")
	if len(hash) != 64 {
		t.Fatalf("хеш = %d символов, ожидалось 64", len(hash))
	}
	if hash == HashTelegramLinkToken("other-value") {
		t.Error("разные значения дали одинаковый хеш")
	}
	if strings.Contains(hash, "secret-value") {
		t.Error("открытое значение попало в хеш")
	}
}

func TestParseStartCommand(t *testing.T) {
	t.Parallel()

	cases := []struct {
		text  string
		token string
		isCmd bool
	}{
		{text: "/start abc", token: "abc", isCmd: true},
		{text: "  /start   abc  ", token: "abc", isCmd: true},
		{text: "/start", token: "", isCmd: true},
		{text: "/start@kargo_bot abc", token: "abc", isCmd: true},
		{text: "/help", isCmd: false},
		{text: "start abc", isCmd: false},
		{text: "", isCmd: false},
	}

	for _, testCase := range cases {
		token, isCmd := ParseStartCommand(testCase.text)
		if isCmd != testCase.isCmd || token != testCase.token {
			t.Errorf("%q: токен %q, команда %v", testCase.text, token, isCmd)
		}
	}
}

func TestTelegramDeepLink(t *testing.T) {
	t.Parallel()

	link, err := TelegramDeepLink("@kargo_bot", "token")
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if link != "https://t.me/kargo_bot?start=token" {
		t.Errorf("ссылка = %q", link)
	}

	if _, err := TelegramDeepLink("", "token"); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("ссылка без имени бота должна отклоняться: %v", err)
	}
	if _, err := TelegramDeepLink("kargo_bot", " "); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("ссылка без токена должна отклоняться: %v", err)
	}
}

func TestTelegramLinkToken(t *testing.T) {
	t.Parallel()

	hash := HashTelegramLinkToken("value")
	expiresAt := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)

	token, err := NewTelegramLinkToken(RecipientID(10), hash, expiresAt)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if token.Used() {
		t.Error("новый токен не должен быть использован")
	}
	if token.Expired(expiresAt.Add(-time.Minute)) {
		t.Error("токен не должен считаться истёкшим до срока")
	}
	if !token.Expired(expiresAt) {
		t.Error("токен должен считаться истёкшим на границе срока")
	}

	if _, err := NewTelegramLinkToken(RecipientID(0), hash, expiresAt); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("нулевой получатель должен отклоняться: %v", err)
	}
	if _, err := NewTelegramLinkToken(RecipientID(10), "short", expiresAt); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("неверный хеш должен отклоняться: %v", err)
	}
	if _, err := NewTelegramLinkToken(RecipientID(10), hash, time.Time{}); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("нулевой срок должен отклоняться: %v", err)
	}
}
