package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Имена переменных окружения метрик, расписания и профилирования.
const (
	EnvMetricsSendBuckets      = "NOTIFIER_METRICS_SEND_BUCKETS"
	EnvMetricsSnapshotInterval = "NOTIFIER_METRICS_SNAPSHOT_INTERVAL"
	EnvMetricsSnapshotTTL      = "NOTIFIER_METRICS_SNAPSHOT_TTL"

	EnvSchedulerSendInterval     = "NOTIFIER_SCHEDULER_SEND_INTERVAL"
	EnvSchedulerOutboxInterval   = "NOTIFIER_SCHEDULER_OUTBOX_INTERVAL"
	EnvSchedulerPurgeInterval    = "NOTIFIER_SCHEDULER_PURGE_INTERVAL"
	EnvSchedulerSnapshotInterval = "NOTIFIER_SCHEDULER_SNAPSHOT_INTERVAL"

	EnvPprofAddr = "NOTIFIER_PPROF_ADDR"
)

// Значения по умолчанию метрик и расписания.
const (
	defaultMetricsSendBuckets      = "0.05,0.1,0.25,0.5,1,2,5,10"
	defaultMetricsSnapshotInterval = 15 * time.Second
	defaultMetricsSnapshotTTL      = time.Minute
	defaultSchedulerPurgeInterval  = time.Hour
	defaultPprofAddr               = ":6060"
)

// MetricsConfig — настройки показателей и их снимков.
type MetricsConfig struct {
	// SendBuckets — границы гистограммы длительности отправки.
	SendBuckets []float64
	// SnapshotInterval — пауза между снимками тяжёлых показателей.
	SnapshotInterval time.Duration
	// SnapshotTTL — время жизни снимка; по истечении значения обновляет задача.
	SnapshotTTL time.Duration
}

// SchedulerConfig — настройки процесса расписания.
//
// Пустое значение интервала означает «взять интервал соответствующего
// процесса»: расписание не меняет поведение отправки и публикации.
type SchedulerConfig struct {
	// SendInterval — пауза между проходами отправки.
	SendInterval time.Duration
	// OutboxInterval — пауза между проходами публикации обратных событий.
	OutboxInterval time.Duration
	// PurgeInterval — пауза между проходами очистки по срокам.
	PurgeInterval time.Duration
	// SnapshotInterval — пауза между снимками показателей.
	SnapshotInterval time.Duration
}

// ProfilingConfig — настройки отдельного сервера профилирования.
type ProfilingConfig struct {
	// Addr — адрес сервера профилирования; пусто отключает сервер.
	Addr string
}

// metrics читает настройки показателей и профилирования.
func (r *reader) metrics() (MetricsConfig, ProfilingConfig) {
	settings := MetricsConfig{
		SendBuckets:      r.floats(EnvMetricsSendBuckets, defaultMetricsSendBuckets),
		SnapshotInterval: r.duration(EnvMetricsSnapshotInterval, defaultMetricsSnapshotInterval),
		SnapshotTTL:      r.duration(EnvMetricsSnapshotTTL, defaultMetricsSnapshotTTL),
	}

	if settings.SnapshotTTL < settings.SnapshotInterval {
		r.problem(EnvMetricsSnapshotTTL, "время жизни снимка не может быть меньше интервала обновления")
	}

	profiling := ProfilingConfig{Addr: strings.TrimSpace(r.raw(EnvPprofAddr))}
	if profiling.Addr == "" {
		profiling.Addr = defaultPprofAddr
	}

	return settings, profiling
}

// scheduler читает интервалы процесса расписания.
//
// Незаданный интервал берётся из настроек соответствующего процесса, поэтому
// расписание по умолчанию работает с теми же паузами, что и отдельные циклы.
func (r *reader) scheduler(sender SenderConfig, outbox OutboxConfig, metrics MetricsConfig) SchedulerConfig {
	settings := SchedulerConfig{
		SendInterval:     r.duration(EnvSchedulerSendInterval, sender.Interval),
		OutboxInterval:   r.duration(EnvSchedulerOutboxInterval, outbox.Interval),
		PurgeInterval:    r.duration(EnvSchedulerPurgeInterval, defaultSchedulerPurgeInterval),
		SnapshotInterval: r.duration(EnvSchedulerSnapshotInterval, metrics.SnapshotInterval),
	}

	if settings.PurgeInterval <= 0 {
		r.problem(EnvSchedulerPurgeInterval, "интервал очистки должен быть положительным")
	}

	return settings
}

// floats читает список дробных чисел: пустое значение берёт умолчание.
func (r *reader) floats(name, fallback string) []float64 {
	raw := strings.TrimSpace(r.raw(name))
	if raw == "" {
		raw = fallback
	}

	parts := strings.Split(raw, ",")
	values := make([]float64, 0, len(parts))

	for _, part := range parts {
		value, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil || value <= 0 {
			r.problem(name, "ожидается список положительных чисел через запятую")
			return []float64{1}
		}
		if len(values) > 0 && value <= values[len(values)-1] {
			r.problem(name, "границы гистограммы должны возрастать")
			return []float64{1}
		}
		values = append(values, value)
	}

	if len(values) == 0 {
		r.problem(name, "нужен хотя бы одна граница гистограммы")
		return []float64{1}
	}

	return values
}

// BucketsString возвращает границы гистограммы в виде строки для журнала.
func (m MetricsConfig) BucketsString() string {
	parts := make([]string, 0, len(m.SendBuckets))
	for _, bucket := range m.SendBuckets {
		parts = append(parts, fmt.Sprintf("%g", bucket))
	}

	return strings.Join(parts, ",")
}
