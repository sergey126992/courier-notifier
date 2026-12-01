// Package health собирает состояние зависимостей сервиса для /health и /ready.
//
// Каждая проверка выполняется со своим таймаутом, отказ одной не мешает
// остальным. Снимок состояния кешируется на короткое время, чтобы частые
// обращения мониторинга не нагружали базу и брокер. В отчёте только состояния
// и короткие коды причин: персональных данных, адресов и секретов нет.
package health

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Check — зависимость, состояние которой проверяется.
type Check interface {
	// Name возвращает техническое имя проверки.
	Name() string
	// Check возвращает ошибку, если зависимость недоступна.
	Check(ctx context.Context) error
}

// Thresholds — источник значений для пороговых проверок.
//
// Реальные значения появятся вместе с Outbox и потребителем брокера;
// до этого проверки порогов не выполняются.
type Thresholds interface {
	// OldestUnpublishedOutboxAge — возраст самого старого неопубликованного события.
	OldestUnpublishedOutboxAge(ctx context.Context) (time.Duration, error)
	// UnackedMessages — число неподтверждённых сообщений.
	UnackedMessages(ctx context.Context) (int, error)
}

// defaultTimeout ограничивает одну проверку, если настройка не задана.
const defaultTimeout = 2 * time.Second

// Имена пороговых проверок.
const (
	checkOutboxAge = "outbox_age"
	checkUnacked   = "unacked"
)

// errThreshold — порог превышен.
var errThreshold = errors.New("порог превышен")

// Options — настройки проверок.
type Options struct {
	// Timeout ограничивает одну проверку зависимости.
	Timeout time.Duration
	// CacheTTL — время жизни снимка состояния; ноль отключает кеш.
	CacheTTL time.Duration
	// OutboxAgeThreshold — допустимый возраст неопубликованного события.
	OutboxAgeThreshold time.Duration
	// PendingThreshold — допустимое число неподтверждённых сообщений.
	PendingThreshold int
	// Thresholds — источник пороговых значений; nil отключает пороговые проверки.
	Thresholds Thresholds
	// Mode — активный режим сервиса; попадает в отчёт без подробностей.
	Mode Mode
	// Version — версия сборки сервиса; попадает в отчёт.
	Version string
	// Now подменяет часы в тестах.
	Now func() time.Time
}

// Checker выполняет проверки с таймаутом и кеширует результат.
type Checker struct {
	checks []Check
	opts   Options

	mu        sync.Mutex
	cached    Report
	cachedAt  time.Time
	hasReport bool
}

// NewChecker собирает проверку состояния из набора зависимостей.
func NewChecker(checks []Check, opts Options) *Checker {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Timeout <= 0 {
		opts.Timeout = defaultTimeout
	}
	if opts.CacheTTL < 0 {
		opts.CacheTTL = 0
	}

	return &Checker{
		checks: append([]Check(nil), checks...),
		opts:   opts,
	}
}

// Report возвращает снимок состояния. Повторный вызов в пределах CacheTTL
// не обращается к зависимостям.
func (c *Checker) Report(ctx context.Context) Report {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.hasReport && c.opts.CacheTTL > 0 && c.opts.Now().Sub(c.cachedAt) < c.opts.CacheTTL {
		return c.cached.clone()
	}

	report := c.collect(ctx)

	c.cached = report
	c.cachedAt = c.opts.Now()
	c.hasReport = true

	return report.clone()
}

// Ready сообщает, можно ли направлять сервису работу.
func (c *Checker) Ready(ctx context.Context) bool {
	return c.Report(ctx).Healthy()
}

// Invalidate сбрасывает кеш: следующий вызов снова обратится к зависимостям.
func (c *Checker) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hasReport = false
}

// outcome — результат одной проверки внутри сбора снимка.
type outcome struct {
	name string
	err  error
}

// collect выполняет все проверки параллельно, каждая со своим таймаутом.
func (c *Checker) collect(ctx context.Context) Report {
	// Отмена запроса вызывающей стороны не должна портить кеш снимка.
	base := context.WithoutCancel(ctx)

	jobs := make([]func() outcome, 0, len(c.checks)+2)
	for _, check := range c.checks {
		jobs = append(jobs, func() outcome {
			return outcome{
				name: check.Name(),
				err:  runWithTimeout(base, c.opts.Timeout, check.Check),
			}
		})
	}

	if c.opts.Thresholds != nil {
		jobs = append(jobs, func() outcome { return c.outboxAgeOutcome(base) })
		jobs = append(jobs, func() outcome { return c.unackedOutcome(base) })
	}

	results := make([]CheckResult, len(jobs))
	var group sync.WaitGroup
	group.Add(len(jobs))

	for index, job := range jobs {
		go func(index int, job func() outcome) {
			defer group.Done()

			result := job()
			results[index] = CheckResult{
				Name:   result.name,
				Status: statusFor(result.err),
				Reason: reasonFor(result.err),
			}
		}(index, job)
	}

	group.Wait()

	status := StatusOK
	for _, result := range results {
		if result.Status != CheckOK {
			status = StatusDegraded
			break
		}
	}

	return Report{
		Status:      status,
		Checks:      results,
		GeneratedAt: c.opts.Now().UTC(),
		Mode:        c.opts.Mode,
		Version:     c.opts.Version,
	}
}

// outboxAgeOutcome проверяет возраст самого старого неопубликованного события.
func (c *Checker) outboxAgeOutcome(ctx context.Context) outcome {
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()

	age, err := c.opts.Thresholds.OldestUnpublishedOutboxAge(ctx)
	if err != nil {
		return outcome{name: checkOutboxAge, err: err}
	}
	if c.opts.OutboxAgeThreshold > 0 && age > c.opts.OutboxAgeThreshold {
		return outcome{name: checkOutboxAge, err: errThreshold}
	}

	return outcome{name: checkOutboxAge}
}

// unackedOutcome проверяет число неподтверждённых сообщений.
func (c *Checker) unackedOutcome(ctx context.Context) outcome {
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()

	pending, err := c.opts.Thresholds.UnackedMessages(ctx)
	if err != nil {
		return outcome{name: checkUnacked, err: err}
	}
	if c.opts.PendingThreshold > 0 && pending > c.opts.PendingThreshold {
		return outcome{name: checkUnacked, err: errThreshold}
	}

	return outcome{name: checkUnacked}
}

// runWithTimeout выполняет проверку с таймаутом и ждёт её завершения.
func runWithTimeout(ctx context.Context, timeout time.Duration, check func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- check(ctx)
	}()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
