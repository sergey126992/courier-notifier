package config

import "time"

// Имена переменных окружения сроков хранения, аварийной очереди и Outbox.
const (
	EnvRetentionDLQ           = "NOTIFIER_RETENTION_DLQ"
	EnvRetentionInbox         = "NOTIFIER_RETENTION_INBOX"
	EnvRetentionNotifications = "NOTIFIER_RETENTION_NOTIFICATIONS"
	EnvRetentionPush          = "NOTIFIER_RETENTION_PUSH"
	EnvRetentionDedup         = "NOTIFIER_RETENTION_DEDUP"

	EnvDLQRedriveBatch = "NOTIFIER_DLQ_REDRIVE_BATCH"

	EnvOutboxInterval    = "NOTIFIER_OUTBOX_INTERVAL"
	EnvOutboxBatchSize   = "NOTIFIER_OUTBOX_BATCH_SIZE"
	EnvOutboxMaxAttempts = "NOTIFIER_OUTBOX_MAX_ATTEMPTS"
	EnvOutboxBackoff     = "NOTIFIER_OUTBOX_BACKOFF"
	EnvOutboxLease       = "NOTIFIER_OUTBOX_LEASE"
)

// Сроки хранения по умолчанию совпадают с требованиями ЧТЗ 4.8.
const (
	defaultRetentionDLQ           = 90 * 24 * time.Hour
	defaultRetentionInbox         = 30 * 24 * time.Hour
	defaultRetentionNotifications = 90 * 24 * time.Hour
	defaultRetentionPush          = 30 * 24 * time.Hour
	defaultRetentionDedup         = 30 * 24 * time.Hour

	defaultDLQRedriveBatch = 50

	defaultOutboxInterval    = 5 * time.Second
	defaultOutboxBatchSize   = 50
	defaultOutboxMaxAttempts = 5
	defaultOutboxBackoff     = "5s,15s,60s,300s,900s"
	defaultOutboxLease       = time.Minute
)

// RetentionConfig — сроки хранения данных сервиса.
type RetentionConfig struct {
	// DLQ — срок хранения разобранных записей очереди необработанных.
	DLQ time.Duration
	// Inbox — срок хранения обработанных входящих сообщений.
	Inbox time.Duration
	// Notifications — срок хранения журнала уведомлений (попытки удаляются каскадом).
	Notifications time.Duration
	// Push — срок хранения журнала тестового push.
	Push time.Duration
	// Dedup — срок хранения ключей дедупликации.
	Dedup time.Duration
}

// DLQConfig — настройки аварийной очереди брокера.
type DLQConfig struct {
	// RedriveBatch — предел сообщений за один возврат.
	RedriveBatch int
}

// OutboxConfig — настройки публикатора обратных событий.
type OutboxConfig struct {
	// Interval — пауза между проходами публикатора.
	Interval time.Duration
	// BatchSize — размер пачки.
	BatchSize int
	// MaxAttempts — предел попыток публикации.
	MaxAttempts int
	// Backoff — ряд пауз между попытками публикации.
	Backoff []time.Duration
	// Lease — время аренды строк на проход публикатора.
	Lease time.Duration
}

// maintenance читает сроки хранения, настройки DLQ и Outbox.
func (r *reader) maintenance() (RetentionConfig, DLQConfig, OutboxConfig) {
	retention := RetentionConfig{
		DLQ:           r.duration(EnvRetentionDLQ, defaultRetentionDLQ),
		Inbox:         r.duration(EnvRetentionInbox, defaultRetentionInbox),
		Notifications: r.duration(EnvRetentionNotifications, defaultRetentionNotifications),
		Push:          r.duration(EnvRetentionPush, defaultRetentionPush),
		Dedup:         r.duration(EnvRetentionDedup, defaultRetentionDedup),
	}

	dlq := DLQConfig{
		RedriveBatch: r.intAtLeast(EnvDLQRedriveBatch, defaultDLQRedriveBatch, 1),
	}

	outbox := OutboxConfig{
		Interval:    r.duration(EnvOutboxInterval, defaultOutboxInterval),
		BatchSize:   r.intAtLeast(EnvOutboxBatchSize, defaultOutboxBatchSize, 1),
		MaxAttempts: r.intAtLeast(EnvOutboxMaxAttempts, defaultOutboxMaxAttempts, 1),
		Backoff:     r.delays(EnvOutboxBackoff, defaultOutboxBackoff),
		Lease:       r.duration(EnvOutboxLease, defaultOutboxLease),
	}

	return retention, dlq, outbox
}
