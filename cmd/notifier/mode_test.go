package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/sergey126992/courier-notifier/internal/config"
)

// modeEnv задаёт минимальное окружение для проверки режима.
func modeEnv(t *testing.T, senderEnabled, publishEnabled string) {
	t.Helper()

	t.Setenv(config.EnvEnvironment, "development")
	t.Setenv(config.EnvHTTPPort, "8082")
	t.Setenv(config.EnvDatabaseDSN, "postgres://notifier:notifier@127.0.0.1:5434/notifier?sslmode=disable")
	t.Setenv(config.EnvBrokerURL, "amqp://notifier:notifier@127.0.0.1:5673/")
	t.Setenv(config.EnvContractsDir, "../../courier/contracts/notifications")
	t.Setenv(config.EnvAPIToken, "test-service-token")
	t.Setenv(config.EnvSenderEnabled, senderEnabled)
	t.Setenv(config.EnvPublishReverseEvents, publishEnabled)
}

// TestProcessesStopOnUnsafeMode проверяет остановку процессов на недопустимой комбинации.
//
// Неверная комбинация флагов — ошибка настроек: процесс не доходит до работы.
func TestProcessesStopOnUnsafeMode(t *testing.T) {
	for _, name := range []string{"serve", "consume", "send", "outbox", "scheduler"} {
		t.Run(name, func(t *testing.T) {
			modeEnv(t, "false", "true")

			var stdout, stderr bytes.Buffer
			code := run([]string{name}, &stdout, &stderr)

			if code != exitUsage {
				t.Fatalf("%s: код = %d, ожидался %d", name, code, exitUsage)
			}
			if !strings.Contains(stderr.String(), config.EnvPublishReverseEvents) {
				t.Errorf("%s: сообщение не называет переменную: %s", name, stderr.String())
			}
			if strings.Contains(stderr.String(), "amqp://") {
				t.Errorf("%s: сообщение раскрывает адрес брокера", name)
			}
		})
	}
}

// TestProcessesAcceptShadowMode проверяет запуск в режиме наблюдения.
//
// Теневая комбинация допустима: проверка настроек проходит, и процесс идёт
// дальше к своим зависимостям.
func TestProcessesAcceptShadowMode(t *testing.T) {
	modeEnv(t, "false", "false")

	cfg, err := config.LoadFromEnv()
	if err != nil {
		t.Fatalf("теневая комбинация отклонена: %v", err)
	}
	if !cfg.Mode.Shadow() {
		t.Error("режим должен считаться теневым")
	}
}
