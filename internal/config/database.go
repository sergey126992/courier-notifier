package config

import (
	"math"
	"time"
)

// Имена переменных окружения пула соединений с PostgreSQL.
const (
	EnvDatabaseMaxConns        = "NOTIFIER_DB_MAX_CONNS"
	EnvDatabaseMinConns        = "NOTIFIER_DB_MIN_CONNS"
	EnvDatabaseMaxConnLifetime = "NOTIFIER_DB_MAX_CONN_LIFETIME"
	EnvDatabaseMaxConnIdleTime = "NOTIFIER_DB_MAX_CONN_IDLE_TIME"
	EnvDatabaseConnectTimeout  = "NOTIFIER_DB_CONNECT_TIMEOUT"
	EnvDatabaseQueryTimeout    = "NOTIFIER_DB_QUERY_TIMEOUT"
	EnvDatabaseConnectAttempts = "NOTIFIER_DB_CONNECT_ATTEMPTS"
	EnvDatabaseRetryDelay      = "NOTIFIER_DB_CONNECT_RETRY_DELAY"
	EnvDatabaseBatchSize       = "NOTIFIER_DB_BATCH_SIZE"
)

// Безопасные значения по умолчанию для локальной разработки.
const (
	defaultDatabaseMaxConns        = 10
	defaultDatabaseMinConns        = 0
	defaultDatabaseMaxConnLifetime = 30 * time.Minute
	defaultDatabaseMaxConnIdleTime = 5 * time.Minute
	defaultDatabaseConnectTimeout  = 5 * time.Second
	defaultDatabaseQueryTimeout    = 10 * time.Second
	defaultDatabaseConnectAttempts = 5
	defaultDatabaseRetryDelay      = 500 * time.Millisecond
	defaultDatabaseBatchSize       = 50
)

// DatabaseConfig — настройки пула соединений и выборки пачек.
type DatabaseConfig struct {
	// MaxConns — предел числа соединений пула.
	MaxConns int32
	// MinConns — минимальное число соединений пула.
	MinConns int32
	// MaxConnLifetime ограничивает время жизни соединения.
	MaxConnLifetime time.Duration
	// MaxConnIdleTime ограничивает простой соединения.
	MaxConnIdleTime time.Duration
	// ConnectTimeout ограничивает установку соединения.
	ConnectTimeout time.Duration
	// QueryTimeout ограничивает один запрос на стороне базы.
	QueryTimeout time.Duration
	// ConnectAttempts — число попыток подключения на старте.
	ConnectAttempts int
	// RetryDelay — пауза между попытками подключения.
	RetryDelay time.Duration
	// BatchSize — размер пачки работы по умолчанию.
	BatchSize int
}

// int32Clamp приводит размер пула к типу поля, ограничивая значение диапазоном:
// больше соединений, чем вмещает int32, драйвер всё равно не поддерживает.
func int32Clamp(value int) int32 {
	switch {
	case value > math.MaxInt32:
		return math.MaxInt32
	case value < math.MinInt32:
		return math.MinInt32
	default:
		return int32(value)
	}
}

func (r *reader) intAtLeast(name string, fallback, minValue int) int {
	value := r.positiveInt(name, fallback)
	if value < minValue {
		r.problem(name, "значение должно быть не меньше минимума")
		return fallback
	}
	return value
}

// DefaultDatabaseConfig возвращает настройки пула по умолчанию.
//
// Служебные команды без собственной конфигурации (например, сравнение
// журналов двух баз) используют их: значения безопасны для чтения.
func DefaultDatabaseConfig() DatabaseConfig {
	return DatabaseConfig{
		MaxConns:        defaultDatabaseMaxConns,
		MinConns:        defaultDatabaseMinConns,
		MaxConnLifetime: defaultDatabaseMaxConnLifetime,
		MaxConnIdleTime: defaultDatabaseMaxConnIdleTime,
		ConnectTimeout:  defaultDatabaseConnectTimeout,
		QueryTimeout:    defaultDatabaseQueryTimeout,
		ConnectAttempts: defaultDatabaseConnectAttempts,
		RetryDelay:      defaultDatabaseRetryDelay,
		BatchSize:       defaultDatabaseBatchSize,
	}
}
