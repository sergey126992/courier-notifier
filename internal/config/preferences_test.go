package config_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/domain"
)

func TestPreferencesDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(lookupFrom(requiredEnv()))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	preferences := cfg.Preferences
	if !slices.Equal(preferences.ChannelPriority, []domain.Channel{domain.ChannelPush, domain.ChannelTelegram, domain.ChannelEmail}) {
		t.Errorf("порядок каналов = %v", preferences.ChannelPriority)
	}
	if preferences.MaxFallbackDepth != 3 {
		t.Errorf("предел глубины = %d", preferences.MaxFallbackDepth)
	}
	if !preferences.IsFallbackCode(domain.ErrorCodeChannelUnavailable) || !preferences.IsFallbackCode(domain.ErrorCodeProviderRejected) {
		t.Errorf("коды замещения = %v", preferences.FallbackErrorCodes)
	}
	if preferences.IsFallbackCode(domain.ErrorCodeSendFailed) {
		t.Error("инфраструктурный код не должен запускать замещение")
	}
	if !preferences.IsQuietHoursChannel(domain.ChannelPush) || preferences.IsQuietHoursChannel(domain.ChannelEmail) {
		t.Errorf("каналы тихих часов = %v", preferences.QuietHoursChannels)
	}
	if !preferences.IsCriticalEvent(domain.EventTypeOrderDelivered) || preferences.IsCriticalEvent(domain.EventTypeOrderCreated) {
		t.Errorf("критичные события = %v", preferences.CriticalEventTypes)
	}
	if preferences.DefaultQuietTimezone != "Europe/Moscow" {
		t.Errorf("таймзона окна = %q", preferences.DefaultQuietTimezone)
	}

	sender := preferences.AllowedEventTypes(domain.RecipientRoleSender)
	if !slices.Contains(sender, domain.EventTypeOrderCreated) || slices.Contains(sender, domain.EventTypeUserContactChanged) {
		t.Errorf("набор отправителя = %v", sender)
	}
	courier := preferences.AllowedEventTypes(domain.RecipientRoleCourier)
	if !slices.Equal(courier, []domain.EventType{domain.EventTypeOrderAssigned, domain.EventTypeOrderCancelled}) {
		t.Errorf("набор курьера = %v", courier)
	}
	if len(preferences.AllowedEventTypes(domain.RecipientRoleDispatcher)) != 0 {
		t.Error("у диспетчера не должно быть типов событий")
	}
	if union := preferences.AllowedEventTypes(""); !slices.Contains(union, domain.EventTypeOrderDelivered) {
		t.Errorf("объединение наборов = %v", union)
	}

	if _, err := preferences.Rules(); err != nil {
		t.Errorf("правила не собрались: %v", err)
	}
	if _, err := preferences.DispatchRules(); err != nil {
		t.Errorf("правила отправки не собрались: %v", err)
	}
}

func TestPreferencesValidation(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvChannelPriority] = "push,sms,email,telegram"
	values[config.EnvFallbackErrorCodes] = "NOTIFICATION_CHANNEL_UNAVAILABLE,UNKNOWN_CODE"
	values[config.EnvQuietHoursChannels] = "push,email"
	values[config.EnvCriticalEventTypes] = "order.delivered,order.unknown"
	values[config.EnvDefaultQuietTimezone] = "Mars/Olympus"
	values[config.EnvSenderEventTypes] = "order.created,order.unknown"
	values[config.EnvMaxFallbackDepth] = "0"

	_, err := config.Load(lookupFrom(values))
	if err == nil {
		t.Fatal("неверные настройки должны отклоняться")
	}

	message := err.Error()
	for _, variable := range []string{
		config.EnvChannelPriority,
		config.EnvFallbackErrorCodes,
		config.EnvQuietHoursChannels,
		config.EnvCriticalEventTypes,
		config.EnvDefaultQuietTimezone,
		config.EnvSenderEventTypes,
		config.EnvMaxFallbackDepth,
	} {
		if !strings.Contains(message, variable) {
			t.Errorf("в сообщении нет переменной %s: %s", variable, message)
		}
	}
	if strings.Contains(message, "Mars/Olympus") {
		t.Errorf("значение переменной попало в сообщение: %s", message)
	}
}

func TestPreferencesEmailLast(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvChannelPriority] = "email,push"

	if _, err := config.Load(lookupFrom(values)); err == nil {
		t.Fatal("email не последним должен отклоняться")
	} else if !strings.Contains(err.Error(), config.EnvChannelPriority) || !strings.Contains(err.Error(), "последним") {
		t.Errorf("ждали указание на переменную и причину: %v", err)
	}

	// Без email порядок недопустим: письмо — обязательный резервный канал.
	values = requiredEnv()
	values[config.EnvChannelPriority] = "telegram,push"
	if _, err := config.Load(lookupFrom(values)); err == nil {
		t.Fatal("порядок без email должен отклоняться")
	} else if !strings.Contains(err.Error(), config.EnvChannelPriority) {
		t.Errorf("нет указания на переменную: %v", err)
	}

	// Корректный порядок сохраняется как задан.
	values = requiredEnv()
	values[config.EnvChannelPriority] = "telegram,push,email"
	cfg, err := config.Load(lookupFrom(values))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if got := cfg.Preferences.ChannelPriority; !slices.Equal(got, []domain.Channel{domain.ChannelTelegram, domain.ChannelPush, domain.ChannelEmail}) {
		t.Errorf("порядок каналов = %v", got)
	}
}
