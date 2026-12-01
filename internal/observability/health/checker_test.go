package health_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/observability/health"
)

// fakeCheck — подставная проверка с заданным результатом.
type fakeCheck struct {
	name  string
	err   error
	runs  atomic.Int32
	block bool
}

func (f *fakeCheck) Name() string { return f.name }

func (f *fakeCheck) Check(ctx context.Context) error {
	f.runs.Add(1)

	if f.block {
		<-ctx.Done()
		return ctx.Err()
	}

	return f.err
}

// fakeThresholds — подставной источник пороговых значений.
type fakeThresholds struct {
	age     time.Duration
	pending int
	err     error
	runs    atomic.Int32
}

func (f *fakeThresholds) OldestUnpublishedOutboxAge(context.Context) (time.Duration, error) {
	f.runs.Add(1)
	return f.age, f.err
}

func (f *fakeThresholds) UnackedMessages(context.Context) (int, error) {
	return f.pending, f.err
}

func TestReportAllHealthy(t *testing.T) {
	t.Parallel()

	checker := health.NewChecker([]health.Check{
		&fakeCheck{name: "contracts"},
		&fakeCheck{name: "database"},
		&fakeCheck{name: "broker"},
	}, health.Options{Timeout: time.Second})

	report := checker.Report(context.Background())

	if !report.Healthy() {
		t.Fatalf("состояние = %s, ожидалось ok", report.Status)
	}
	if len(report.Checks) != 3 {
		t.Fatalf("число проверок = %d", len(report.Checks))
	}
	if report.GeneratedAt.IsZero() {
		t.Error("момент формирования не заполнен")
	}

	body := report.Body()
	if body.Status != "ok" {
		t.Errorf("статус тела = %q", body.Status)
	}
	for _, name := range []string{"contracts", "database", "broker"} {
		if body.Checks[name] != health.CheckOK {
			t.Errorf("проверка %s = %q", name, body.Checks[name])
		}
	}
}

func TestReportSingleFailureDegrades(t *testing.T) {
	t.Parallel()

	checker := health.NewChecker([]health.Check{
		&fakeCheck{name: "contracts"},
		&fakeCheck{name: "database", err: errors.New("нет соединения")},
		&fakeCheck{name: "broker"},
	}, health.Options{Timeout: time.Second})

	report := checker.Report(context.Background())

	if report.Status != health.StatusDegraded {
		t.Fatalf("состояние = %s, ожидалось degraded", report.Status)
	}

	codes := make(map[string]string, len(report.Checks))
	for _, check := range report.Checks {
		codes[check.Name] = check.Status
	}
	if codes["database"] != health.CheckError {
		t.Errorf("база = %q", codes["database"])
	}
	if codes["contracts"] != health.CheckOK || codes["broker"] != health.CheckOK {
		t.Errorf("соседние проверки не должны страдать: %v", codes)
	}
}

func TestReportTimeout(t *testing.T) {
	t.Parallel()

	checker := health.NewChecker([]health.Check{
		&fakeCheck{name: "broker", block: true},
	}, health.Options{Timeout: 20 * time.Millisecond})

	started := time.Now()
	report := checker.Report(context.Background())
	elapsed := time.Since(started)

	if elapsed > time.Second {
		t.Fatalf("проверка не уложилась в таймаут: %s", elapsed)
	}
	if report.Status != health.StatusDegraded {
		t.Fatalf("состояние = %s", report.Status)
	}
	if report.Checks[0].Reason != health.ReasonTimeout {
		t.Errorf("код причины = %q, ожидался timeout", report.Checks[0].Reason)
	}
}

func TestReportCacheSkipsDependencies(t *testing.T) {
	t.Parallel()

	check := &fakeCheck{name: "database"}
	checker := health.NewChecker([]health.Check{check}, health.Options{
		Timeout:  time.Second,
		CacheTTL: time.Minute,
	})

	checker.Report(context.Background())
	checker.Report(context.Background())

	if runs := check.runs.Load(); runs != 1 {
		t.Fatalf("проверка выполнена %d раз, ожидался один", runs)
	}

	checker.Invalidate()
	checker.Report(context.Background())

	if runs := check.runs.Load(); runs != 2 {
		t.Fatalf("после сброса кеша проверка выполнена %d раз", runs)
	}
}

func TestReportThresholds(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		thresholds *fakeThresholds
		wantStatus health.Status
		wantReason string
	}{
		{
			name:       "в пределах порогов",
			thresholds: &fakeThresholds{age: time.Minute, pending: 5},
			wantStatus: health.StatusOK,
		},
		{
			name:       "превышен возраст outbox",
			thresholds: &fakeThresholds{age: time.Hour, pending: 5},
			wantStatus: health.StatusDegraded,
			wantReason: health.ReasonThreshold,
		},
		{
			name:       "превышено число неподтверждённых",
			thresholds: &fakeThresholds{age: time.Minute, pending: 500},
			wantStatus: health.StatusDegraded,
			wantReason: health.ReasonThreshold,
		},
		{
			name:       "источник порогов недоступен",
			thresholds: &fakeThresholds{err: errors.New("нет соединения")},
			wantStatus: health.StatusDegraded,
			wantReason: health.ReasonUnavailable,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			checker := health.NewChecker(nil, health.Options{
				Timeout:            time.Second,
				OutboxAgeThreshold: 5 * time.Minute,
				PendingThreshold:   100,
				Thresholds:         test.thresholds,
			})

			report := checker.Report(context.Background())

			if report.Status != test.wantStatus {
				t.Fatalf("состояние = %s, ожидалось %s", report.Status, test.wantStatus)
			}
			if len(report.Checks) != 2 {
				t.Fatalf("число пороговых проверок = %d", len(report.Checks))
			}
			if test.wantReason != "" {
				for _, check := range report.Checks {
					if check.Status == health.CheckOK {
						continue
					}
					if check.Reason != test.wantReason {
						t.Errorf("причина %s = %q, ожидалась %q", check.Name, check.Reason, test.wantReason)
					}
				}
			}
		})
	}
}

func TestReportWithoutThresholdsHasNoThresholdChecks(t *testing.T) {
	t.Parallel()

	checker := health.NewChecker([]health.Check{&fakeCheck{name: "database"}}, health.Options{Timeout: time.Second})

	report := checker.Report(context.Background())

	if len(report.Checks) != 1 {
		t.Fatalf("проверок = %d, ожидалась одна", len(report.Checks))
	}
	if !checker.Ready(context.Background()) {
		t.Error("готовность должна подтверждаться")
	}
}
