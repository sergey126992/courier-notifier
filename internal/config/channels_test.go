package config_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/domain"
)

func TestChannelsDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(lookupFrom(requiredEnv()))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	if !slices.Equal(cfg.EnabledChannels, []domain.Channel{domain.ChannelEmail, domain.ChannelPush}) {
		t.Errorf("включённые каналы = %v", cfg.EnabledChannels)
	}
	if cfg.TelegramEnabled() {
		t.Error("канал Telegram по умолчанию выключен")
	}
	if cfg.Telegram.Client != config.TelegramClientHTTP || cfg.Telegram.UpdatesMode != config.TelegramUpdatesPolling {
		t.Errorf("клиент и режим Telegram = %q/%q", cfg.Telegram.Client, cfg.Telegram.UpdatesMode)
	}
	if cfg.Telegram.MessageLimit != domain.DefaultTelegramMessageLimit || cfg.Telegram.LinkTokenTTL != 15*time.Minute {
		t.Errorf("лимит и срок токена = %d/%s", cfg.Telegram.MessageLimit, cfg.Telegram.LinkTokenTTL)
	}
	if cfg.Push.Provider != config.PushProviderFake {
		t.Errorf("провайдер push = %q", cfg.Push.Provider)
	}

	enabled := cfg.EnabledChannelSet()
	if !enabled.Contains(domain.ChannelEmail) || enabled.Contains(domain.ChannelTelegram) {
		t.Error("набор включённых каналов собран неверно")
	}
}

func TestTelegramEnabledValidation(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvEnabledChannels] = "email,push,telegram"
	values[config.EnvTelegramBotToken] = "super-secret-token-value"
	values[config.EnvTelegramUpdatesMode] = "webhook"

	_, err := config.Load(lookupFrom(values))
	if err == nil {
		t.Fatal("неполная настройка Telegram должна отклоняться")
	}

	message := err.Error()
	for _, variable := range []string{
		config.EnvTelegramBotUsername,
		config.EnvTelegramWebhookSecret,
	} {
		if !strings.Contains(message, variable) {
			t.Errorf("в сообщении нет переменной %s: %s", variable, message)
		}
	}
	if strings.Contains(message, "super-secret-token-value") {
		t.Errorf("секрет попал в сообщение: %s", message)
	}

	// Полный набор проходит.
	values[config.EnvTelegramBotUsername] = "kargo_bot"
	values[config.EnvTelegramWebhookSecret] = "webhook-secret"
	cfg, err := config.Load(lookupFrom(values))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if !cfg.TelegramEnabled() || cfg.Telegram.UpdatesMode != config.TelegramUpdatesWebhook {
		t.Errorf("настройки Telegram = %+v", cfg.Telegram)
	}
}

func TestTelegramClientAndModeValidation(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvTelegramClient] = "grpc"
	values[config.EnvTelegramUpdatesMode] = "push"
	values[config.EnvTelegramAPIURL] = "ftp://telegram.test"

	_, err := config.Load(lookupFrom(values))
	if err == nil {
		t.Fatal("неверные значения Telegram должны отклоняться")
	}

	for _, variable := range []string{
		config.EnvTelegramClient,
		config.EnvTelegramUpdatesMode,
		config.EnvTelegramAPIURL,
	} {
		if !strings.Contains(err.Error(), variable) {
			t.Errorf("в сообщении нет переменной %s: %v", variable, err)
		}
	}
}

func TestPushProviderValidation(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvPushProvider] = "apns"
	if _, err := config.Load(lookupFrom(values)); err == nil {
		t.Fatal("неизвестный провайдер push должен отклоняться")
	} else if !strings.Contains(err.Error(), config.EnvPushProvider) {
		t.Errorf("нет указания на переменную: %v", err)
	}

	values = requiredEnv()
	values[config.EnvPushProvider] = "fcm"
	_, err := config.Load(lookupFrom(values))
	if err == nil {
		t.Fatal("fcm без кредов должен отклоняться")
	}
	for _, variable := range []string{config.EnvFCMProjectID, config.EnvFCMCredentials} {
		if !strings.Contains(err.Error(), variable) {
			t.Errorf("в сообщении нет переменной %s: %v", variable, err)
		}
	}

	values[config.EnvFCMProjectID] = "kargo-test"
	values[config.EnvFCMCredentials] = "/etc/secrets/fcm.json"
	cfg, err := config.Load(lookupFrom(values))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if cfg.Push.Provider != config.PushProviderFCM || cfg.Push.ProjectID != "kargo-test" {
		t.Errorf("настройки FCM = %+v", cfg.Push)
	}
}
