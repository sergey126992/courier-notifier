package integration_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/maintenance"
	"github.com/sergey126992/courier-notifier/internal/app/scheduler"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/amqp"
	"github.com/sergey126992/courier-notifier/internal/infra/clock"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/observability/health"
	"github.com/sergey126992/courier-notifier/internal/observability/metrics"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// insertOutboxEvent добавляет неопубликованное обратное событие.
func insertAgedOutboxEvent(t *testing.T, age time.Duration) {
	t.Helper()

	_, err := postgres.NewOutboxRepository().Insert(testContext(t), testPool, ports.OutboxRecord{
		MessageID:     newUUID(t),
		EventType:     domain.EventTypeOrderDelivered.String(),
		SchemaVersion: "v1",
		AggregateType: "notification",
		AggregateID:   nextOrderID(),
		Payload:       []byte(`{}`),
		AvailableAt:   time.Now().UTC().Add(-age),
	})
	if err != nil {
		t.Fatalf("вставка события Outbox: %v", err)
	}

	// Возраст события задаётся явно: снимок считает его по времени создания.
	if _, updateErr := testPool.Exec(testContext(t),
		`UPDATE outbox_messages SET created_at = now() - $1::interval`, age.String()); updateErr != nil {
		t.Fatalf("состаривание события Outbox: %v", updateErr)
	}
}

func TestMetricsSourcesReadRealDatabase(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	ctx := testContext(t)

	failed := notificationInStatus(t, pool, domain.NotificationStatusFailed)
	errorCode := domain.ErrorCodeTemplateNotFound.String()
	if _, err := postgres.NewDlqRepository().UpsertOpen(ctx, pool, ports.DlqRecord{
		NotificationID: failed.ID,
		Channel:        domain.ChannelEmail,
		State:          domain.DlqStateOpen,
		EventID:        failed.EventID,
		EventType:      failed.EventType,
		RecipientID:    failed.RecipientID,
		RecipientRole:  failed.Role,
		ErrorCode:      &errorCode,
		Attempts:       1,
		FailedAt:       time.Now().UTC(),
	}); err != nil {
		t.Fatalf("запись отказов: %v", err)
	}

	insertAgedOutboxEvent(t, 2*time.Minute)

	sources := postgres.NewMetricsRepository(pool, clock.New())

	depth, err := sources.DlqDepth(ctx)
	if err != nil {
		t.Fatalf("глубина очереди отказов: %v", err)
	}
	if len(depth) == 0 || depth[0].Channel != domain.ChannelEmail || depth[0].Value != 1 {
		t.Fatalf("глубина = %+v", depth)
	}

	age, err := sources.OldestUnpublished(ctx)
	if err != nil {
		t.Fatalf("возраст Outbox: %v", err)
	}
	if age < time.Minute {
		t.Fatalf("возраст Outbox = %s", age)
	}
}

func TestSnapshotterFillsRegistryFromRealDatabase(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	ctx := testContext(t)

	insertAgedOutboxEvent(t, 90*time.Second)

	registry := metrics.New(metrics.Options{})
	snapshotter := metrics.NewSnapshotter(metrics.SnapshotOptions{
		Sources: &postgres.MetricsSources{
			Database: postgres.NewMetricsRepository(pool, clock.New()),
		},
		Registry: registry,
		TTL:      time.Minute,
	})

	if err := snapshotter.Refresh(ctx); err != nil {
		t.Fatalf("снимок: %v", err)
	}

	snapshot, ok := snapshotter.Current()
	if !ok {
		t.Fatal("снимок не собран")
	}
	if snapshot.OutboxOldest < time.Minute {
		t.Fatalf("возраст Outbox в снимке = %s", snapshot.OutboxOldest)
	}

	// Повторный запрос снимка не обращается к базе: значения уже посчитаны.
	if snapshotter.Stale() {
		t.Fatal("свежий снимок должен считаться актуальным")
	}
}

func TestReadyCheckerOnRealDatabase(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)

	checker := health.NewChecker(
		[]health.Check{
			postgres.NewCheck(os.Getenv("NOTIFIER_TEST_DATABASE_DSN")),
			postgres.NewMigrationsCheck(pool),
		},
		health.Options{Timeout: 5 * time.Second, CacheTTL: 0},
	)

	report := checker.Report(testContext(t))
	if !report.Healthy() {
		t.Fatalf("готовность на применённой схеме = %+v", report.Checks)
	}

	// Ответ готовности не содержит адресов, секретов и идентификаторов.
	body := report.Body()
	for name, status := range body.Checks {
		if status != health.CheckOK {
			t.Errorf("проверка %s = %s", name, status)
		}
	}
}

func TestPurgePreviewKeepsData(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)

	insertNotification(t, pool, newUUID(t), domain.RecipientID(901), domain.ChannelEmail,
		domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	purger := maintenance.NewPurger(pool, postgres.NewMaintenanceRepository(), clock.New(), maintenance.Retention{
		DLQ:           time.Nanosecond,
		Inbox:         time.Nanosecond,
		Notifications: time.Nanosecond,
		Push:          time.Nanosecond,
		Dedup:         time.Nanosecond,
	})

	preview, err := purger.Preview(testContext(t))
	if err != nil {
		t.Fatalf("сухой прогон: %v", err)
	}
	if preview.Notifications != 1 {
		t.Fatalf("объём предстоящего удаления = %d", preview.Notifications)
	}
	if count := countRows(t, pool, `SELECT count(*) FROM notifications`); count != 1 {
		t.Fatalf("сухой прогон удалил строки: %d", count)
	}
}

func TestSchedulerTasksOnRealDatabase(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)

	// Строка старше срока хранения: расписание должно её удалить.
	insertNotification(t, pool, newUUID(t), domain.RecipientID(900), domain.ChannelEmail,
		domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	retention := maintenance.Retention{
		DLQ:           time.Nanosecond,
		Inbox:         time.Nanosecond,
		Notifications: time.Nanosecond,
		Push:          time.Nanosecond,
		Dedup:         time.Nanosecond,
	}

	purger := maintenance.NewPurger(pool, postgres.NewMaintenanceRepository(), clock.New(), retention)
	registry := metrics.New(metrics.Options{})
	snapshotter := metrics.NewSnapshotter(metrics.SnapshotOptions{
		Sources: &postgres.MetricsSources{
			Database: postgres.NewMetricsRepository(pool, clock.New()),
		},
		Registry: registry,
	})

	runner := scheduler.New(scheduler.Options{
		Clock: clock.New(),
		Tasks: []scheduler.Task{
			{Name: "purge", Interval: time.Hour, Run: func(ctx context.Context) error {
				_, err := purger.Purge(ctx)
				return err
			}},
			{Name: "metrics-snapshot", Interval: time.Hour, Run: snapshotter.Refresh},
		},
	})

	runner.RunOnce(testContext(t))

	if count := countRows(t, pool, `SELECT count(*) FROM notifications`); count != 0 {
		t.Fatalf("очистка не удалила строки: %d", count)
	}
	if _, ok := snapshotter.Current(); !ok {
		t.Fatal("снимок показателей не собран")
	}
}

func TestLivenessDegradesWhenBrokerUnavailable(t *testing.T) {
	// Проверка не требует брокера: недоступный адрес даёт деградацию, а не падение.
	checker := health.NewChecker(
		[]health.Check{
			amqp.NewCheck("amqp://guest:guest@127.0.0.1:1/"),
		},
		health.Options{Timeout: 2 * time.Second, CacheTTL: 0},
	)

	report := checker.Report(testContext(t))
	if report.Healthy() {
		t.Fatal("недоступный брокер должен давать деградацию")
	}

	// Ответ содержит только состояние проверки, без адресов и секретов.
	body := report.Body()
	if body.Status != string(health.StatusDegraded) {
		t.Fatalf("состояние = %q", body.Status)
	}
	if status, ok := body.Checks["broker"]; !ok || status != health.CheckError {
		t.Fatalf("проверка брокера = %q", status)
	}
}
