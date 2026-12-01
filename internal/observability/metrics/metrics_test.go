package metrics_test

import (
	"context"
	"errors"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability/metrics"
)

// fakeClock — управляемые часы для задачи снимка.
type fakeClock struct {
	now time.Time
}

// Now возвращает текущий момент подставных часов.
func (c *fakeClock) Now() time.Time { return c.now }

// Advance сдвигает часы вперёд.
func (c *fakeClock) Advance(delta time.Duration) { c.now = c.now.Add(delta) }

// fakeSources — подставной источник тяжёлых показателей.
type fakeSources struct {
	dlq      []metrics.DlqDepthItem
	queues   []metrics.QueueStat
	outbox   time.Duration
	err      error
	dlqCalls int
	queueErr bool
}

// DlqDepth отдаёт заданную глубину очереди отказов.
func (s *fakeSources) DlqDepth(context.Context) ([]metrics.DlqDepthItem, error) {
	s.dlqCalls++
	if s.err != nil {
		return nil, s.err
	}

	return s.dlq, nil
}

// Queues отдаёт заданное состояние очередей.
func (s *fakeSources) Queues(context.Context) ([]metrics.QueueStat, error) {
	if s.queueErr {
		return nil, errSource
	}

	return s.queues, nil
}

// OldestUnpublished отдаёт заданный возраст старейшего события.
func (s *fakeSources) OldestUnpublished(context.Context) (time.Duration, error) {
	if s.err != nil {
		return 0, s.err
	}

	return s.outbox, nil
}

// errSource — сбой источника в проверках.
var errSource = errors.New("источник недоступен")

// scrape собирает вывод маршрута метрик.
func scrape(t *testing.T, registry *metrics.Registry) (string, string) {
	t.Helper()

	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(context.Background(), nethttp.MethodGet, "/metrics", nil)
	registry.Handler().ServeHTTP(recorder, request)

	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("код отдачи метрик = %d", recorder.Code)
	}

	return recorder.Header().Get("Content-Type"), recorder.Body.String()
}

func TestHandlerWritesPrometheusFormat(t *testing.T) {
	t.Parallel()

	registry := metrics.New(metrics.Options{SendBuckets: []float64{0.1, 1}})
	registry.ObserveSend(domain.ChannelEmail, domain.NotificationStatusSent, 150*time.Millisecond)
	registry.ObserveSend(domain.ChannelPush, domain.NotificationStatusFailed, 20*time.Millisecond)
	registry.ObserveSend(domain.ChannelTelegram, domain.NotificationStatusError, 900*time.Millisecond)
	registry.ObserveHTTP("/api/v1/notifications", nethttp.MethodGet, nethttp.StatusOK, 10*time.Millisecond)
	registry.Apply(metrics.Snapshot{
		DlqDepth:     []metrics.DlqDepthItem{{Channel: domain.ChannelEmail, State: domain.DlqStateOpen, Value: 3}},
		Queues:       []metrics.QueueStat{{Queue: "events.orders.notifier", Pending: 7, Lag: 90 * time.Second}},
		OutboxOldest: 45 * time.Second,
	})

	contentType, body := scrape(t, registry)

	if !strings.Contains(contentType, "version=0.0.4") {
		t.Errorf("тип содержимого = %q", contentType)
	}

	required := []string{
		"# TYPE " + metrics.NameSentTotal + " counter",
		"# TYPE " + metrics.NameFailedTotal + " counter",
		"# TYPE " + metrics.NameRetriedTotal + " counter",
		"# TYPE " + metrics.NameSendDuration + " histogram",
		"# TYPE " + metrics.NameHTTPRequests + " counter",
		"# TYPE " + metrics.NameHTTPDuration + " histogram",
		"# TYPE " + metrics.NameDlqDepth + " gauge",
		"# TYPE " + metrics.NameConsumerPending + " gauge",
		"# TYPE " + metrics.NameConsumerLag + " gauge",
		"# TYPE " + metrics.NameOutboxOldest + " gauge",
		`notifications_sent_total{channel="email"} 1`,
		`notifications_failed_total{channel="push"} 1`,
		`notifications_retried_total{channel="telegram"} 1`,
		`notifications_http_requests_total{method="GET",route="/api/v1/notifications",status="200"} 1`,
		`notifications_dlq_depth{channel="email",state="open"} 3`,
		`notifications_consumer_pending{queue="events.orders.notifier"} 7`,
		`notifications_consumer_lag_seconds{queue="events.orders.notifier"} 90`,
		"notifications_outbox_oldest_unpublished_seconds 45",
		`notifications_send_duration_seconds_bucket{channel="email",le="0.1"} 0`,
	}

	for _, fragment := range required {
		if !strings.Contains(body, fragment) {
			t.Errorf("в выводе нет %q", fragment)
		}
	}
}

func TestLabelsStayWithinWhitelist(t *testing.T) {
	t.Parallel()

	registry := metrics.New(metrics.Options{})
	registry.ObserveSend(domain.Channel("sms"), domain.NotificationStatusSent, time.Millisecond)
	registry.ObserveHTTP("/api/v1/notifications/\"quoted\"\nnewline", "TRACE", 42, time.Millisecond)
	registry.Apply(metrics.Snapshot{
		DlqDepth: []metrics.DlqDepthItem{{Channel: domain.Channel("sms"), State: domain.DlqState("weird"), Value: 1}},
		Queues:   []metrics.QueueStat{{Queue: "events.orders\"\n", Pending: 1}},
	})

	_, body := scrape(t, registry)

	for _, forbidden := range []string{"sms", "weird", "TRACE", "quoted", "42"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("в метках найдено запрещённое значение %q:\n%s", forbidden, body)
		}
	}

	for _, expected := range []string{`channel="unknown"`, `state="unknown"`, `queue="unknown"`, `route="unknown"`, `method="unknown"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("нет метки %q:\n%s", expected, body)
		}
	}
}

func TestSnapshotRefreshAndExpiry(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{now: time.Date(2026, time.November, 22, 12, 0, 0, 0, time.UTC)}
	sources := &fakeSources{
		dlq:    []metrics.DlqDepthItem{{Channel: domain.ChannelPush, State: domain.DlqStateOpen, Value: 2}},
		queues: []metrics.QueueStat{{Queue: "events.orders.notifier", Pending: 4, Lag: time.Minute}},
		outbox: 30 * time.Second,
	}

	snapshotter := metrics.NewSnapshotter(metrics.SnapshotOptions{
		Sources: sources,
		TTL:     time.Minute,
		Now:     clock.Now,
	})

	if !snapshotter.Stale() {
		t.Fatal("без снимка состояние должно быть просроченным")
	}
	if err := snapshotter.Refresh(context.Background()); err != nil {
		t.Fatalf("снимок: %v", err)
	}
	if snapshotter.Stale() {
		t.Fatal("свежий снимок не должен быть просроченным")
	}

	before := sources.dlqCalls
	if _, err := snapshotter.OldestUnpublishedOutboxAge(context.Background()); err != nil {
		t.Fatalf("порог: %v", err)
	}
	if sources.dlqCalls != before {
		t.Error("свежий снимок не должен обращаться к источнику")
	}

	clock.Advance(2 * time.Minute)
	if !snapshotter.Stale() {
		t.Fatal("просроченный снимок должен требовать обновления")
	}

	age, err := snapshotter.OldestUnpublishedOutboxAge(context.Background())
	if err != nil || age != 30*time.Second {
		t.Fatalf("возраст Outbox = %s, %v", age, err)
	}
	if sources.dlqCalls <= before {
		t.Error("просроченный снимок должен обновляться источником")
	}

	pending, err := snapshotter.UnackedMessages(context.Background())
	if err != nil || pending != 4 {
		t.Fatalf("неподтверждённые = %d, %v", pending, err)
	}
}

func TestSnapshotKeepsPreviousOnSourceFailure(t *testing.T) {
	t.Parallel()

	registry := metrics.New(metrics.Options{})
	sources := &fakeSources{
		dlq:    []metrics.DlqDepthItem{{Channel: domain.ChannelEmail, State: domain.DlqStateOpen, Value: 5}},
		queues: []metrics.QueueStat{{Queue: "events.orders.notifier", Pending: 2}},
		outbox: time.Minute,
	}

	snapshotter := metrics.NewSnapshotter(metrics.SnapshotOptions{Sources: sources, Registry: registry})
	if err := snapshotter.Refresh(context.Background()); err != nil {
		t.Fatalf("первый снимок: %v", err)
	}

	sources.err = errSource
	if err := snapshotter.Refresh(context.Background()); err == nil {
		t.Fatal("сбой источника должен возвращать ошибку")
	}

	previous, ok := snapshotter.Current()
	if !ok || previous.OutboxOldest != time.Minute || len(previous.DlqDepth) != 1 {
		t.Fatalf("прежний снимок потерян: %+v", previous)
	}

	_, body := scrape(t, registry)
	if !strings.Contains(body, `notifications_outbox_oldest_unpublished_seconds 60`) {
		t.Errorf("отдача потеряла прежнее значение:\n%s", body)
	}
}

func TestSnapshotFailureOnQueues(t *testing.T) {
	t.Parallel()

	sources := &fakeSources{queueErr: true}
	snapshotter := metrics.NewSnapshotter(metrics.SnapshotOptions{Sources: sources})

	if err := snapshotter.Refresh(context.Background()); err == nil {
		t.Fatal("сбой очередей должен возвращать ошибку")
	}
	if _, ok := snapshotter.Current(); ok {
		t.Fatal("снимок не должен считаться готовым")
	}
}
