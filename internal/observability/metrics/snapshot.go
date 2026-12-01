package metrics

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability"
)

// DlqDepthItem — глубина очереди необработанных отправок по каналу и состоянию.
type DlqDepthItem struct {
	Channel domain.Channel
	State   domain.DlqState
	Value   float64
}

// QueueStat — состояние рабочей очереди потребителя.
type QueueStat struct {
	// Queue — имя очереди.
	Queue string
	// Pending — число сообщений, ожидающих обработки.
	Pending int
	// Lag — возраст самого старого сообщения.
	Lag time.Duration
}

// Snapshot — готовые значения тяжёлых показателей.
type Snapshot struct {
	// DlqDepth — глубина очереди отказов по каналу и состоянию.
	DlqDepth []DlqDepthItem
	// Queues — состояние рабочих очередей.
	Queues []QueueStat
	// OutboxOldest — возраст самого старого неопубликованного события.
	OutboxOldest time.Duration
	// TakenAt — момент снимка.
	TakenAt time.Time
}

// Sources — источники тяжёлых показателей.
//
// Источники вызываются только задачей снимка: маршрут метрик к ним не
// обращается.
type Sources interface {
	// DlqDepth считает записи очереди отказов по каналу и состоянию.
	DlqDepth(ctx context.Context) ([]DlqDepthItem, error)
	// Queues читает состояние рабочих очередей.
	Queues(ctx context.Context) ([]QueueStat, error)
	// OldestUnpublished возвращает возраст самого старого неотправленного события.
	OldestUnpublished(ctx context.Context) (time.Duration, error)
}

// SnapshotOptions — настройки задачи снимка.
type SnapshotOptions struct {
	// Sources — источники значений.
	Sources Sources
	// Registry — реестр, куда переносятся значения; nil отключает перенос.
	Registry *Registry
	// TTL — время жизни снимка; ноль отключает проверку свежести.
	TTL time.Duration
	// Logger — журнал задачи; nil отключает записи.
	Logger *slog.Logger
	// Now подменяет часы в тестах.
	Now func() time.Time
}

// Snapshotter считает тяжёлые показатели и держит их в памяти процесса.
//
// Недоступный источник не роняет отдачу: остаются прежние значения, а сбой
// пишется в журнал техническим кодом без содержимого ошибки.
type Snapshotter struct {
	sources  Sources
	registry *Registry
	ttl      time.Duration
	logger   *slog.Logger
	now      func() time.Time

	mu      sync.Mutex
	current Snapshot
	hasData bool
	takenAt time.Time
}

// NewSnapshotter создаёт задачу снимка.
func NewSnapshotter(options SnapshotOptions) *Snapshotter {
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}

	return &Snapshotter{
		sources:  options.Sources,
		registry: options.Registry,
		ttl:      options.TTL,
		logger:   logger,
		now:      now,
	}
}

// Refresh считает новый снимок и переносит значения в реестр.
//
// Отказ любого источника оставляет прежние значения целиком: частичный снимок
// хуже устаревшего, потому что скрывает деградацию.
func (s *Snapshotter) Refresh(ctx context.Context) error {
	if s.sources == nil {
		return nil
	}

	dlqDepth, dlqErr := s.sources.DlqDepth(ctx)
	queues, queueErr := s.sources.Queues(ctx)
	outbox, outboxErr := s.sources.OldestUnpublished(ctx)

	switch {
	case dlqErr != nil:
		s.fail(ctx, "dlq-depth", dlqErr)
		return dlqErr
	case queueErr != nil:
		s.fail(ctx, "queues", queueErr)
		return queueErr
	case outboxErr != nil:
		s.fail(ctx, "outbox-oldest", outboxErr)
		return outboxErr
	}

	snapshot := Snapshot{
		DlqDepth:     dlqDepth,
		Queues:       queues,
		OutboxOldest: outbox,
		TakenAt:      s.now().UTC(),
	}

	s.mu.Lock()
	s.current = snapshot
	s.hasData = true
	s.takenAt = s.now()
	s.mu.Unlock()

	if s.registry != nil {
		s.registry.Apply(snapshot)
	}

	return nil
}

// Current возвращает текущий снимок и признак его наличия.
func (s *Snapshotter) Current() (Snapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.current, s.hasData
}

// Stale сообщает, что снимок отсутствует или просрочен.
func (s *Snapshotter) Stale() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.hasData {
		return true
	}
	if s.ttl <= 0 {
		return false
	}

	return s.now().Sub(s.takenAt) >= s.ttl
}

// OldestUnpublishedOutboxAge возвращает возраст старейшего неопубликованного события.
//
// Свежий снимок отдаётся без обращения к источнику; просроченный — считается
// заново, чтобы пороговая проверка не опиралась на устаревшие данные.
func (s *Snapshotter) OldestUnpublishedOutboxAge(ctx context.Context) (time.Duration, error) {
	if s.Stale() {
		if err := s.Refresh(ctx); err != nil {
			return 0, err
		}
	}

	snapshot, ok := s.Current()
	if !ok {
		return 0, nil
	}

	return snapshot.OutboxOldest, nil
}

// UnackedMessages возвращает суммарное число ожидающих сообщений в очередях.
func (s *Snapshotter) UnackedMessages(ctx context.Context) (int, error) {
	if s.Stale() {
		if err := s.Refresh(ctx); err != nil {
			return 0, err
		}
	}

	snapshot, ok := s.Current()
	if !ok {
		return 0, nil
	}

	total := 0
	for _, queue := range snapshot.Queues {
		total += queue.Pending
	}

	return total, nil
}

// fail пишет сбой источника техническим кодом без текста ошибки.
func (s *Snapshotter) fail(ctx context.Context, code string, _ error) {
	s.logger.WarnContext(context.WithoutCancel(ctx), "Снимок показателей не обновлён.",
		slog.String(observability.FieldStatus, "degraded"),
		slog.String(observability.FieldErrorCode, code))
}
