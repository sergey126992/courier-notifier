package config_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/config"
)

// requiredEnv — минимальный набор обязательных переменных.
func requiredEnv() map[string]string {
	return map[string]string{
		config.EnvEnvironment:  "development",
		config.EnvHTTPPort:     "8082",
		config.EnvDatabaseDSN:  "postgres://notifier:notifier@localhost:5434/notifier?sslmode=disable",
		config.EnvBrokerURL:    "amqp://notifier:notifier@localhost:5673/",
		config.EnvContractsDir: "../../courier/contracts/notifications",
		config.EnvAPIToken:     "test-service-token",
	}
}

func lookupFrom(values map[string]string) config.Lookup {
	return func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}
}

func TestLoadFullSet(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvLogLevel] = "debug"
	values[config.EnvShutdownTimeout] = "15s"
	values[config.EnvHealthTimeout] = "1s"
	values[config.EnvHealthCacheTTL] = "3s"
	values[config.EnvOutboxAgeThreshold] = "2m"
	values[config.EnvPendingThreshold] = "42"

	cfg, err := config.Load(lookupFrom(values))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	if cfg.Environment != config.EnvironmentDevelopment {
		t.Errorf("окружение = %q", cfg.Environment)
	}
	if cfg.HTTPPort != 8082 {
		t.Errorf("порт = %d", cfg.HTTPPort)
	}
	if got, want := cfg.Addr(), ":8082"; got != want {
		t.Errorf("адрес = %q, ожидалось %q", got, want)
	}
	if cfg.LogLevel != config.LogLevelDebug || cfg.LogLevel.SlogLevel() != -4 {
		t.Errorf("уровень журнала = %q", cfg.LogLevel)
	}
	if cfg.ShutdownTimeout != 15*time.Second {
		t.Errorf("таймаут остановки = %s", cfg.ShutdownTimeout)
	}
	if cfg.Health.CheckTimeout != time.Second {
		t.Errorf("таймаут проверки = %s", cfg.Health.CheckTimeout)
	}
	if cfg.Health.CacheTTL != 3*time.Second {
		t.Errorf("время жизни снимка = %s", cfg.Health.CacheTTL)
	}
	if cfg.Health.OutboxAgeThreshold != 2*time.Minute {
		t.Errorf("порог возраста Outbox = %s", cfg.Health.OutboxAgeThreshold)
	}
	if cfg.Health.PendingThreshold != 42 {
		t.Errorf("порог неподтверждённых = %d", cfg.Health.PendingThreshold)
	}
}

func TestLoadDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(lookupFrom(requiredEnv()))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	if cfg.LogLevel != config.LogLevelInfo {
		t.Errorf("уровень по умолчанию = %q", cfg.LogLevel)
	}
	if cfg.ShutdownTimeout != 10*time.Second {
		t.Errorf("таймаут остановки по умолчанию = %s", cfg.ShutdownTimeout)
	}
	if cfg.Health.CacheTTL != 5*time.Second {
		t.Errorf("время жизни снимка по умолчанию = %s", cfg.Health.CacheTTL)
	}
	if cfg.Health.PendingThreshold != 100 {
		t.Errorf("порог неподтверждённых по умолчанию = %d", cfg.Health.PendingThreshold)
	}
}

func TestLoadMissingRequiredNamesVariable(t *testing.T) {
	t.Parallel()

	_, err := config.Load(lookupFrom(map[string]string{}))
	if err == nil {
		t.Fatal("ожидалась ошибка об отсутствии настроек")
	}

	var validation *config.ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("ошибка не является ValidationError: %T", err)
	}

	required := []string{
		config.EnvEnvironment,
		config.EnvHTTPPort,
		config.EnvDatabaseDSN,
		config.EnvBrokerURL,
		config.EnvContractsDir,
	}
	for _, name := range required {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("в сообщении нет имени переменной %s: %s", name, err)
		}
	}
}

func TestLoadNeverPrintsSecrets(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvDatabaseDSN] = "mysql://notifier:supersecret@localhost/db"
	values[config.EnvBrokerURL] = "http://notifier:supersecret@localhost:5673/"

	_, err := config.Load(lookupFrom(values))
	if err == nil {
		t.Fatal("ожидалась ошибка о неверной строке подключения")
	}

	if strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("значение секрета попало в сообщение: %s", err)
	}
	if !strings.Contains(err.Error(), config.EnvDatabaseDSN) || !strings.Contains(err.Error(), config.EnvBrokerURL) {
		t.Errorf("сообщение должно называть переменные: %s", err)
	}
}

func TestLoadRejectsUnknownEnvironment(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvEnvironment] = "local"

	_, err := config.Load(lookupFrom(values))
	if err == nil || !strings.Contains(err.Error(), config.EnvEnvironment) {
		t.Fatalf("ожидалась ошибка об окружении, получено: %v", err)
	}
}

func TestLoadRejectsInvalidPortAndDuration(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvHTTPPort] = "8082x"
	values[config.EnvHealthTimeout] = "soon"

	_, err := config.Load(lookupFrom(values))
	if err == nil {
		t.Fatal("ожидалась ошибка о порте и длительности")
	}

	for _, name := range []string{config.EnvHTTPPort, config.EnvHealthTimeout} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("в сообщении нет имени переменной %s: %s", name, err)
		}
	}
}

func TestMetricsAndSchedulerSettings(t *testing.T) {
	t.Parallel()

	values := requiredEnv()
	values[config.EnvMetricsSendBuckets] = "0.2,0.5,2"
	values[config.EnvMetricsSnapshotInterval] = "20s"
	values[config.EnvMetricsSnapshotTTL] = "2m"
	values[config.EnvSchedulerPurgeInterval] = "30m"
	values[config.EnvPprofAddr] = "127.0.0.1:6061"

	cfg, err := config.Load(lookupFrom(values))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	if len(cfg.Metrics.SendBuckets) != 3 || cfg.Metrics.SendBuckets[2] != 2 {
		t.Errorf("границы гистограммы = %v", cfg.Metrics.SendBuckets)
	}
	if cfg.Metrics.SnapshotInterval != 20*time.Second || cfg.Metrics.SnapshotTTL != 2*time.Minute {
		t.Errorf("снимок = %s / %s", cfg.Metrics.SnapshotInterval, cfg.Metrics.SnapshotTTL)
	}
	if cfg.Scheduler.PurgeInterval != 30*time.Minute {
		t.Errorf("интервал очистки = %s", cfg.Scheduler.PurgeInterval)
	}

	// Расписание по умолчанию работает с паузами отдельных процессов.
	if cfg.Scheduler.SendInterval != cfg.Sender.Interval {
		t.Errorf("интервал отправки = %s, ожидалось %s", cfg.Scheduler.SendInterval, cfg.Sender.Interval)
	}
	if cfg.Scheduler.OutboxInterval != cfg.Outbox.Interval {
		t.Errorf("интервал Outbox = %s, ожидалось %s", cfg.Scheduler.OutboxInterval, cfg.Outbox.Interval)
	}
	if cfg.Scheduler.SnapshotInterval != cfg.Metrics.SnapshotInterval {
		t.Errorf("интервал снимка = %s", cfg.Scheduler.SnapshotInterval)
	}
	if cfg.Profiling.Addr != "127.0.0.1:6061" {
		t.Errorf("адрес профилирования = %q", cfg.Profiling.Addr)
	}
}

func TestMetricsSettingsRejected(t *testing.T) {
	t.Parallel()

	cases := map[string][2]string{
		"не возрастающие границы": {config.EnvMetricsSendBuckets, "1,0.5"},
		"отрицательная граница":   {config.EnvMetricsSendBuckets, "-1"},
		"снимок короче интервала": {config.EnvMetricsSnapshotTTL, "1s"},
	}

	for name, testCase := range cases {
		values := requiredEnv()
		values[testCase[0]] = testCase[1]

		if _, err := config.Load(lookupFrom(values)); err == nil {
			t.Errorf("%s: конфигурация принята", name)
		}
	}
}

func TestModeFlagsDefaultToShadow(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(lookupFrom(requiredEnv()))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	if cfg.Mode.SenderEnabled || cfg.Mode.PublishReverseEvents {
		t.Fatalf("режим по умолчанию = %+v, ожидался теневой", cfg.Mode)
	}
	if !cfg.Mode.Shadow() {
		t.Error("режим по умолчанию должен считаться теневым")
	}
}

func TestModeFlagsAllowedCombinations(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		sender  string
		publish string
	}{
		"тень":            {sender: "false", publish: "false"},
		"только отправка": {sender: "true", publish: "false"},
		"переключение":    {sender: "true", publish: "true"},
		"значения 1/0":    {sender: "1", publish: "0"},
	}

	for name, values := range cases {
		env := requiredEnv()
		env[config.EnvSenderEnabled] = values.sender
		env[config.EnvPublishReverseEvents] = values.publish

		if _, err := config.Load(lookupFrom(env)); err != nil {
			t.Errorf("%s: конфигурация отклонена: %v", name, err)
		}
	}
}

func TestModeRejectsPublishingWithoutSender(t *testing.T) {
	t.Parallel()

	env := requiredEnv()
	env[config.EnvSenderEnabled] = "false"
	env[config.EnvPublishReverseEvents] = "true"

	_, err := config.Load(lookupFrom(env))
	if err == nil {
		t.Fatal("комбинация «отправка выключена, публикация включена» принята")
	}

	message := err.Error()
	if !strings.Contains(message, config.EnvPublishReverseEvents) {
		t.Errorf("в сообщении нет имени переменной: %s", message)
	}
	if !strings.Contains(message, "требует включённой отправки") {
		t.Errorf("сообщение не объясняет причину: %s", message)
	}

	// В сообщении нет значений флагов и секретов окружения.
	for _, secret := range []string{"amqp://", "postgres://", "test-service-token"} {
		if strings.Contains(message, secret) {
			t.Errorf("сообщение раскрывает значение %q: %s", secret, message)
		}
	}
}
