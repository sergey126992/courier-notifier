package config_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/config"
)

func TestSenderDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(lookupFrom(requiredEnv()))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	if cfg.Sender.Interval != 5*time.Second || cfg.Sender.BatchSize != 50 {
		t.Errorf("поллер = %s/%d", cfg.Sender.Interval, cfg.Sender.BatchSize)
	}
	if cfg.Sender.MaxAttempts != 5 || cfg.Sender.JitterRatio != 0.2 {
		t.Errorf("попытки/разброс = %d/%f", cfg.Sender.MaxAttempts, cfg.Sender.JitterRatio)
	}
	if len(cfg.Sender.Backoff) != 5 || cfg.Sender.Backoff[0] != 10*time.Second || cfg.Sender.Backoff[4] != 300*time.Second {
		t.Errorf("ряд пауз = %v", cfg.Sender.Backoff)
	}
	if cfg.Sender.AttemptMessageLimit != 200 {
		t.Errorf("предел сообщения = %d", cfg.Sender.AttemptMessageLimit)
	}
	if cfg.SMTP.Host != "127.0.0.1" || cfg.SMTP.Port != 1027 || cfg.SMTP.TLS != config.SMTPTLSNone {
		t.Errorf("SMTP = %+v", cfg.SMTP)
	}
	if cfg.SMTP.Timeout != 10*time.Second || cfg.SMTP.From == "" {
		t.Errorf("SMTP таймаут/отправитель = %s/%q", cfg.SMTP.Timeout, cfg.SMTP.From)
	}
	if cfg.SMTP.Addr() != "127.0.0.1:1027" {
		t.Errorf("адрес SMTP = %q", cfg.SMTP.Addr())
	}
	if !strings.Contains(cfg.TrackingURL, "{tracking_code}") {
		t.Errorf("ссылка трекинга = %q", cfg.TrackingURL)
	}
	if len(cfg.Push.FakeFailRecipients) != 0 {
		t.Errorf("список отказа push по умолчанию не пуст: %v", cfg.Push.FakeFailRecipients)
	}
}

func TestSenderCustomValues(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvSenderInterval] = "2s"
	values[config.EnvSenderBatchSize] = "10"
	values[config.EnvSenderMaxAttempts] = "3"
	values[config.EnvSenderBackoff] = "1s,2s"
	values[config.EnvSenderJitter] = "0.5"
	values[config.EnvAttemptMessageLimit] = "120"
	values[config.EnvSMTPHost] = "mailpit"
	values[config.EnvSMTPPort] = "1025"
	values[config.EnvSMTPTLS] = "STARTTLS"
	values[config.EnvSMTPTimeout] = "3s"
	values[config.EnvSMTPFrom] = "sender@example.test"
	values[config.EnvTrackingURL] = "https://example.test/t/{tracking_code}"
	values[config.EnvPushFakeFailRecipients] = "5, 9"

	cfg, err := config.Load(lookupFrom(values))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	if cfg.Sender.Interval != 2*time.Second || cfg.Sender.BatchSize != 10 || cfg.Sender.MaxAttempts != 3 {
		t.Errorf("поллер = %+v", cfg.Sender)
	}
	if len(cfg.Sender.Backoff) != 2 || cfg.Sender.JitterRatio != 0.5 {
		t.Errorf("повторы = %+v", cfg.Sender)
	}
	if cfg.SMTP.TLS != config.SMTPTLSStartTLS || cfg.SMTP.Port != 1025 || cfg.SMTP.Host != "mailpit" {
		t.Errorf("SMTP = %+v", cfg.SMTP)
	}
	if cfg.TrackingURL != "https://example.test/t/{tracking_code}" {
		t.Errorf("ссылка трекинга = %q", cfg.TrackingURL)
	}
	if len(cfg.Push.FakeFailRecipients) != 2 || cfg.Push.FakeFailRecipients[0] != 5 {
		t.Errorf("список отказа push = %v", cfg.Push.FakeFailRecipients)
	}
}

func TestSenderValidation(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		values map[string]string
		want   string
	}{
		{"неверный режим TLS", map[string]string{config.EnvSMTPTLS: "ssl3"}, config.EnvSMTPTLS},
		{"неверный порт", map[string]string{config.EnvSMTPPort: "70000"}, config.EnvSMTPPort},
		{"пустой отправитель", map[string]string{config.EnvSMTPFrom: " "}, config.EnvSMTPFrom},
		{"отправитель без адреса", map[string]string{config.EnvSMTPFrom: "notifier"}, config.EnvSMTPFrom},
		{"нет подстановки трекинга", map[string]string{config.EnvTrackingURL: "https://example.test/t/"}, config.EnvTrackingURL},
		{"неверный ряд пауз", map[string]string{config.EnvSenderBackoff: "10s,soon"}, config.EnvSenderBackoff},
		{"нулевой размер пачки", map[string]string{config.EnvSenderBatchSize: "0"}, config.EnvSenderBatchSize},
		{"нулевой предел попыток", map[string]string{config.EnvSenderMaxAttempts: "0"}, config.EnvSenderMaxAttempts},
		{"разброс больше единицы", map[string]string{config.EnvSenderJitter: "1.5"}, config.EnvSenderJitter},
		{"неверный список отказа push", map[string]string{config.EnvPushFakeFailRecipients: "5,abc"}, config.EnvPushFakeFailRecipients},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			values := requiredEnv()
			for name, value := range testCase.values {
				values[name] = value
			}

			_, err := config.Load(lookupFrom(values))
			if err == nil {
				t.Fatal("ожидалась ошибка конфигурации")
			}
			var validation *config.ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("ожидалась ValidationError: %T", err)
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Errorf("ошибка не называет %s: %v", testCase.want, err)
			}
			if strings.Contains(err.Error(), "sender@example.test") {
				t.Errorf("адрес отправителя попал в ошибку: %v", err)
			}
		})
	}
}
