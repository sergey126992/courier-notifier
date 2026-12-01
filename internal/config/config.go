// Package config читает настройки сервиса из переменных окружения и проверяет
// их целиком до создания зависимостей.
//
// Правила слоя:
//   - единственный источник настроек — переменные окружения;
//   - обязательные значения не имеют значения по умолчанию: окружение, порт
//     HTTP, строка подключения к базе, адрес брокера и каталог общих схем;
//   - в сообщении об ошибке есть только имя переменной и причина, значения
//     секретов не печатаются никогда;
//   - чтение сосредоточено в Load, поэтому тесты передают подставной поиск
//     переменных и не зависят от окружения процесса.
package config

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
)

// Имена переменных окружения сервиса.
const (
	EnvEnvironment        = "NOTIFIER_ENV"
	EnvHTTPPort           = "NOTIFIER_HTTP_PORT"
	EnvDatabaseDSN        = "NOTIFIER_DB_DSN"
	EnvBrokerURL          = "NOTIFIER_RABBITMQ_URL"
	EnvContractsDir       = "NOTIFIER_CONTRACTS_DIR"
	EnvLogLevel           = "NOTIFIER_LOG_LEVEL"
	EnvShutdownTimeout    = "NOTIFIER_SHUTDOWN_TIMEOUT"
	EnvHealthTimeout      = "NOTIFIER_HEALTH_TIMEOUT"
	EnvHealthCacheTTL     = "NOTIFIER_HEALTH_CACHE_TTL"
	EnvOutboxAgeThreshold = "NOTIFIER_HEALTH_OUTBOX_AGE_THRESHOLD"
	EnvPendingThreshold   = "NOTIFIER_HEALTH_PENDING_THRESHOLD"
)

// Значения по умолчанию для необязательных настроек: безопасны для разработки.
const (
	defaultLogLevel           = LogLevelInfo
	defaultShutdownTimeout    = 10 * time.Second
	defaultHealthTimeout      = 2 * time.Second
	defaultHealthCacheTTL     = 5 * time.Second
	defaultOutboxAgeThreshold = 5 * time.Minute
	defaultPendingThreshold   = 100
)

// Environment — имя окружения, в котором работает сервис.
type Environment string

// Допустимые окружения сервиса.
const (
	EnvironmentDevelopment Environment = "development"
	EnvironmentTest        Environment = "test"
	EnvironmentStaging     Environment = "staging"
	EnvironmentProduction  Environment = "production"
)

// environments — закрытый перечень значений NOTIFIER_ENV.
var environments = []Environment{
	EnvironmentDevelopment,
	EnvironmentTest,
	EnvironmentStaging,
	EnvironmentProduction,
}

// LogLevel — уровень структурного журнала.
type LogLevel string

// Допустимые уровни журнала.
const (
	LogLevelDebug LogLevel = "debug"
	LogLevelInfo  LogLevel = "info"
	LogLevelWarn  LogLevel = "warn"
	LogLevelError LogLevel = "error"
)

// logLevels — закрытый перечень значений NOTIFIER_LOG_LEVEL.
var logLevels = []LogLevel{LogLevelDebug, LogLevelInfo, LogLevelWarn, LogLevelError}

// SlogLevel переводит уровень журнала в значение log/slog.
func (l LogLevel) SlogLevel() slog.Level {
	switch l {
	case LogLevelDebug:
		return slog.LevelDebug
	case LogLevelWarn:
		return slog.LevelWarn
	case LogLevelError:
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// HealthConfig — настройки проверок самочувствия.
type HealthConfig struct {
	// CheckTimeout ограничивает одну проверку зависимости.
	CheckTimeout time.Duration
	// CacheTTL — время жизни снимка состояния.
	CacheTTL time.Duration
	// OutboxAgeThreshold — порог возраста самого старого неопубликованного события.
	OutboxAgeThreshold time.Duration
	// PendingThreshold — порог числа неподтверждённых сообщений.
	PendingThreshold int
}

// Config — проверенные настройки сервиса.
type Config struct {
	Environment     Environment
	HTTPPort        int
	DatabaseDSN     string
	BrokerURL       string
	ContractsDir    string
	LogLevel        LogLevel
	ShutdownTimeout time.Duration
	Health          HealthConfig
	Database        DatabaseConfig
	Broker          BrokerConfig
	Sender          SenderConfig
	SMTP            SMTPConfig
	Push            PushConfig
	TrackingURL     string
	Retention       RetentionConfig
	DLQ             DLQConfig
	Outbox          OutboxConfig
	Preferences     PreferencesConfig
	EnabledChannels []domain.Channel
	Telegram        TelegramConfig
	API             APIConfig
	Metrics         MetricsConfig
	Scheduler       SchedulerConfig
	Profiling       ProfilingConfig
	Mode            ModeConfig
}

// Addr — адрес прослушивания HTTP-сервера.
func (c *Config) Addr() string {
	return fmt.Sprintf(":%d", c.HTTPPort)
}

// IsDevelopment сообщает, что сервис запущен в локальном окружении.
func (c *Config) IsDevelopment() bool {
	return c.Environment == EnvironmentDevelopment
}

// FieldError — проблема одной настройки: имя переменной и причина.
type FieldError struct {
	Variable string
	Reason   string
}

func (e FieldError) Error() string {
	return e.Variable + ": " + e.Reason
}

// ValidationError собирает все найденные проблемы конфигурации сразу, чтобы
// исправить их одним проходом.
type ValidationError struct {
	Problems []FieldError
}

func (e *ValidationError) Error() string {
	var b strings.Builder
	b.WriteString("некорректная конфигурация:")
	for _, problem := range e.Problems {
		b.WriteString("\n  - ")
		b.WriteString(problem.Error())
	}
	return b.String()
}

// Lookup ищет значение переменной окружения.
type Lookup func(name string) (string, bool)

// LoadFromEnv читает настройки из окружения процесса.
func LoadFromEnv() (*Config, error) {
	return Load(os.LookupEnv)
}

// Load читает и проверяет настройки через переданный поиск переменных.
func Load(lookup Lookup) (*Config, error) {
	r := &reader{lookup: lookup}
	cfg := &Config{}

	environment := r.required(EnvEnvironment)
	if environment != "" {
		value := Environment(environment)
		if !slices.Contains(environments, value) {
			r.problem(EnvEnvironment, "недопустимое окружение; ожидается development, test, staging или production")
		}
		cfg.Environment = value
	}

	if raw := r.required(EnvHTTPPort); raw != "" {
		number, err := strconv.Atoi(raw)
		switch {
		case err != nil:
			r.problem(EnvHTTPPort, "порт должен быть целым числом")
		case number < 1 || number > 65535:
			r.problem(EnvHTTPPort, "порт должен быть в диапазоне 1–65535")
		default:
			cfg.HTTPPort = number
		}
	}

	cfg.DatabaseDSN = r.required(EnvDatabaseDSN)
	if cfg.DatabaseDSN != "" && !hasScheme(cfg.DatabaseDSN, "postgres", "postgresql") {
		r.problem(EnvDatabaseDSN, "ожидается строка подключения PostgreSQL вида postgres://…")
	}

	cfg.BrokerURL = r.required(EnvBrokerURL)
	if cfg.BrokerURL != "" && !hasScheme(cfg.BrokerURL, "amqp", "amqps") {
		r.problem(EnvBrokerURL, "ожидается адрес брокера вида amqp://… или amqps://…")
	}
	cfg.Broker = r.broker(cfg.BrokerURL)
	cfg.BrokerURL = cfg.Broker.URL
	cfg.Sender, cfg.SMTP, cfg.Push, cfg.TrackingURL = r.sender()
	cfg.Retention, cfg.DLQ, cfg.Outbox = r.maintenance()
	cfg.Preferences = r.preferences()
	cfg.EnabledChannels, cfg.Telegram = r.channels()
	cfg.API = r.api()
	cfg.Metrics, cfg.Profiling = r.metrics()
	cfg.Mode = r.mode()
	cfg.Scheduler = r.scheduler(cfg.Sender, cfg.Outbox, cfg.Metrics)

	cfg.ContractsDir = r.required(EnvContractsDir)

	cfg.LogLevel = defaultLogLevel
	if raw := strings.ToLower(strings.TrimSpace(r.raw(EnvLogLevel))); raw != "" {
		level := LogLevel(raw)
		if !slices.Contains(logLevels, level) {
			r.problem(EnvLogLevel, "уровень должен быть debug, info, warn или error")
		} else {
			cfg.LogLevel = level
		}
	}

	cfg.ShutdownTimeout = r.duration(EnvShutdownTimeout, defaultShutdownTimeout)
	cfg.Health.CheckTimeout = r.duration(EnvHealthTimeout, defaultHealthTimeout)
	cfg.Health.CacheTTL = r.duration(EnvHealthCacheTTL, defaultHealthCacheTTL)
	cfg.Health.OutboxAgeThreshold = r.duration(EnvOutboxAgeThreshold, defaultOutboxAgeThreshold)
	cfg.Health.PendingThreshold = r.positiveInt(EnvPendingThreshold, defaultPendingThreshold)

	cfg.Database.MaxConns = int32Clamp(r.intAtLeast(EnvDatabaseMaxConns, defaultDatabaseMaxConns, 1))
	cfg.Database.MinConns = int32Clamp(r.intAtLeast(EnvDatabaseMinConns, defaultDatabaseMinConns, 0))
	if cfg.Database.MinConns > cfg.Database.MaxConns {
		r.problem(EnvDatabaseMinConns, "минимум соединений не может превышать максимум")
		cfg.Database.MinConns = 0
	}
	cfg.Database.MaxConnLifetime = r.duration(EnvDatabaseMaxConnLifetime, defaultDatabaseMaxConnLifetime)
	cfg.Database.MaxConnIdleTime = r.duration(EnvDatabaseMaxConnIdleTime, defaultDatabaseMaxConnIdleTime)
	cfg.Database.ConnectTimeout = r.duration(EnvDatabaseConnectTimeout, defaultDatabaseConnectTimeout)
	cfg.Database.QueryTimeout = r.duration(EnvDatabaseQueryTimeout, defaultDatabaseQueryTimeout)
	cfg.Database.ConnectAttempts = r.intAtLeast(EnvDatabaseConnectAttempts, defaultDatabaseConnectAttempts, 1)
	cfg.Database.RetryDelay = r.duration(EnvDatabaseRetryDelay, defaultDatabaseRetryDelay)
	cfg.Database.BatchSize = r.intAtLeast(EnvDatabaseBatchSize, defaultDatabaseBatchSize, 1)

	r.validateChannels(cfg)

	if len(r.problems) > 0 {
		return nil, &ValidationError{Problems: r.problems}
	}

	return cfg, nil
}

// reader накапливает проблемы, чтобы вернуть их одним списком.
type reader struct {
	lookup   Lookup
	problems []FieldError
}

func (r *reader) raw(name string) string {
	if r.lookup == nil {
		return ""
	}
	value, ok := r.lookup(name)
	if !ok {
		return ""
	}
	return value
}

func (r *reader) required(name string) string {
	value := strings.TrimSpace(r.raw(name))
	if value == "" {
		r.problem(name, "не задана")
	}
	return value
}

func (r *reader) duration(name string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(r.raw(name))
	if raw == "" {
		return fallback
	}

	parsed, err := time.ParseDuration(raw)
	if err != nil {
		r.problem(name, "ожидается длительность, например 5s или 2m")
		return fallback
	}
	if parsed <= 0 {
		r.problem(name, "длительность должна быть больше нуля")
		return fallback
	}

	return parsed
}

func (r *reader) positiveInt(name string, fallback int) int {
	raw := strings.TrimSpace(r.raw(name))
	if raw == "" {
		return fallback
	}

	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < 0 {
		r.problem(name, "ожидается целое неотрицательное число")
		return fallback
	}

	return parsed
}

func (r *reader) problem(name, reason string) {
	r.problems = append(r.problems, FieldError{Variable: name, Reason: reason})
}

// hasScheme проверяет схему адреса, не сохраняя и не печатая его значение.
func hasScheme(value string, schemes ...string) bool {
	parsed, err := url.Parse(value)
	if err != nil {
		return false
	}
	return slices.Contains(schemes, parsed.Scheme)
}
