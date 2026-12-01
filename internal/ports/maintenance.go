package ports

import (
	"context"
	"time"
)

// PurgeCutoffs — моменты, раньше которых строки подлежат удалению.
type PurgeCutoffs struct {
	DLQ           time.Time
	Inbox         time.Time
	Notifications time.Time
	Push          time.Time
	Dedup         time.Time
}

// PurgeCounts — число удалённых строк по таблицам.
type PurgeCounts struct {
	DLQ           int64
	Inbox         int64
	Notifications int64
	Push          int64
	Dedup         int64
}

// MaintenanceRepository удаляет строки по срокам хранения.
type MaintenanceRepository interface {
	Purge(ctx context.Context, q Querier, cutoffs PurgeCutoffs) (PurgeCounts, error)
	// Count считает строки, которые были бы удалены: сухой прогон.
	Count(ctx context.Context, q Querier, cutoffs PurgeCutoffs) (PurgeCounts, error)
}

// DeadLetterRedriver возвращает сообщения аварийной очереди в основной обмен.
type DeadLetterRedriver interface {
	// Redrive возвращает число возвращённых сообщений.
	Redrive(ctx context.Context, limit int) (int, error)
}
