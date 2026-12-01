package config_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/config"
)

func TestDatabaseDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(lookupFrom(requiredEnv()))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if cfg.Database.MaxConns != 10 || cfg.Database.MinConns != 0 {
		t.Errorf("размер пула = %d/%d", cfg.Database.MaxConns, cfg.Database.MinConns)
	}
	if cfg.Database.ConnectAttempts != 5 || cfg.Database.BatchSize != 50 {
		t.Errorf("попытки/пачка = %d/%d", cfg.Database.ConnectAttempts, cfg.Database.BatchSize)
	}
	if cfg.Database.QueryTimeout != 10*time.Second || cfg.Database.ConnectTimeout != 5*time.Second {
		t.Errorf("таймауты = %s/%s", cfg.Database.QueryTimeout, cfg.Database.ConnectTimeout)
	}
}

func TestDatabaseCustomValues(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvDatabaseMaxConns] = "20"
	values[config.EnvDatabaseMinConns] = "2"
	values[config.EnvDatabaseMaxConnLifetime] = "1h"
	values[config.EnvDatabaseMaxConnIdleTime] = "10m"
	values[config.EnvDatabaseConnectTimeout] = "3s"
	values[config.EnvDatabaseQueryTimeout] = "7s"
	values[config.EnvDatabaseConnectAttempts] = "7"
	values[config.EnvDatabaseRetryDelay] = "250ms"
	values[config.EnvDatabaseBatchSize] = "25"

	cfg, err := config.Load(lookupFrom(values))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if cfg.Database.MaxConns != 20 || cfg.Database.MinConns != 2 || cfg.Database.BatchSize != 25 {
		t.Errorf("настройки пула не прочитаны: %+v", cfg.Database)
	}
	if cfg.Database.MaxConnLifetime != time.Hour || cfg.Database.MaxConnIdleTime != 10*time.Minute {
		t.Errorf("время жизни соединений: %+v", cfg.Database)
	}
	if cfg.Database.ConnectAttempts != 7 || cfg.Database.RetryDelay != 250*time.Millisecond {
		t.Errorf("повторы подключения: %+v", cfg.Database)
	}
}

func TestDatabaseValidation(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		values map[string]string
	}{
		{"нулевой максимум", map[string]string{config.EnvDatabaseMaxConns: "0"}},
		{"минимум больше максимума", map[string]string{config.EnvDatabaseMinConns: "20"}},
		{"ноль попыток", map[string]string{config.EnvDatabaseConnectAttempts: "0"}},
		{"ноль пачки", map[string]string{config.EnvDatabaseBatchSize: "0"}},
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
			if !strings.Contains(err.Error(), "NOTIFIER_DB_") {
				t.Errorf("ошибка не называет переменную: %v", err)
			}
		})
	}
}
