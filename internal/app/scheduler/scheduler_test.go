package scheduler_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/scheduler"
)

// fakeClock — управляемые часы расписания.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now возвращает текущий момент подставных часов.
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

// Advance сдвигает часы на паузу.
func (c *fakeClock) Advance(delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = c.now.Add(delta)
}

// recorder считает проходы задачи и сообщает о каждом.
type recorder struct {
	mu      sync.Mutex
	runs    int
	entered chan struct{}
	done    chan struct{}
	block   chan struct{}
	err     error
	panic   bool
}

// newRecorder создаёт счётчик проходов.
func newRecorder() *recorder {
	return &recorder{
		entered: make(chan struct{}, 16),
		done:    make(chan struct{}, 16),
	}
}

// task возвращает проход, который учитывается счётчиком.
func (r *recorder) task() func(context.Context) error {
	return func(context.Context) error {
		signal(r.entered)

		if r.panic {
			panic("сбой задачи")
		}
		if r.block != nil {
			// Начатый проход не прерывается сигналом остановки.
			<-r.block
		}

		r.mu.Lock()
		r.runs++
		r.mu.Unlock()

		signal(r.done)

		return r.err
	}
}

// signal отправляет отметку, не блокируя проход.
func signal(channel chan struct{}) {
	select {
	case channel <- struct{}{}:
	default:
	}
}

// count возвращает число выполненных проходов.
func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.runs
}

// waitPass ждёт один проход вместе с ограничением времени.
func waitPass(t *testing.T, r *recorder) {
	t.Helper()

	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		t.Fatal("проход задачи не выполнен")
	}
}

func TestSchedulerHonoursIntervals(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{now: time.Date(2026, time.November, 22, 12, 0, 0, 0, time.UTC)}
	wake := make(chan time.Time)

	send := newRecorder()
	snapshot := newRecorder()

	runner := scheduler.New(scheduler.Options{
		Clock: clock,
		Wake:  wake,
		Tasks: []scheduler.Task{
			{Name: "send", Interval: 2 * time.Second, Run: send.task()},
			{Name: "metrics-snapshot", Interval: time.Second, Immediate: true, Run: snapshot.task()},
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = runner.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	// Первый проход снимка выполняется сразу при запуске.
	waitPass(t, snapshot)

	// Через секунду наступает только проход снимка: отправка ждёт двух секунд.
	clock.Advance(time.Second)
	wake <- clock.Now()
	waitPass(t, snapshot)
	if got := send.count(); got != 0 {
		t.Fatalf("отправка выполнена раньше срока: %d", got)
	}

	clock.Advance(time.Second)
	wake <- clock.Now()
	waitPass(t, send)

	if got := snapshot.count(); got != 3 {
		t.Errorf("проходов снимка = %d", got)
	}
	if got := send.count(); got != 1 {
		t.Errorf("проходов отправки = %d", got)
	}
}

func TestSchedulerStopWaitsForRunningTask(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{now: time.Date(2026, time.November, 22, 12, 0, 0, 0, time.UTC)}
	wake := make(chan time.Time)

	blocked := newRecorder()
	blocked.block = make(chan struct{})

	runner := scheduler.New(scheduler.Options{
		Clock: clock,
		Wake:  wake,
		Tasks: []scheduler.Task{
			{Name: "send", Interval: time.Second, Immediate: true, Run: blocked.task()},
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()

	// Первый проход начался сразу при запуске и ждёт разрешения.
	<-blocked.entered

	// Остановка приходит во время прохода: начатый проход должен завершиться.
	cancel()

	finished := make(chan struct{})
	go func() {
		close(blocked.block)
		if err := <-done; err != nil {
			t.Errorf("расписание завершилось с ошибкой: %v", err)
		}
		close(finished)
	}()

	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("расписание не завершилось после остановки")
	}

	if got := blocked.count(); got != 1 {
		t.Fatalf("начатый проход не завершён: %d", got)
	}
}

func TestSchedulerIsolatesTaskFailures(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{now: time.Date(2026, time.November, 22, 12, 0, 0, 0, time.UTC)}
	wake := make(chan time.Time)

	failing := newRecorder()
	failing.err = errors.New("сбой задачи")
	panicking := newRecorder()
	panicking.panic = true
	healthy := newRecorder()

	runner := scheduler.New(scheduler.Options{
		Clock: clock,
		Wake:  wake,
		Tasks: []scheduler.Task{
			{Name: "send", Interval: time.Second, Immediate: true, Run: failing.task()},
			{Name: "outbox", Interval: time.Second, Immediate: true, Run: panicking.task()},
			{Name: "purge", Interval: time.Second, Immediate: true, Run: healthy.task()},
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = runner.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	wake <- clock.Now()

	waitPass(t, healthy)

	if failing.count() != 1 {
		t.Errorf("сбойная задача не выполнена: %d", failing.count())
	}
	if panicking.count() != 0 {
		t.Errorf("паникующая задача учтена: %d", panicking.count())
	}
}

func TestSchedulerRunOnceRunsEveryTask(t *testing.T) {
	t.Parallel()

	first := newRecorder()
	second := newRecorder()

	runner := scheduler.New(scheduler.Options{
		Tasks: []scheduler.Task{
			{Name: "send", Interval: time.Second, Run: first.task()},
			{Name: "purge", Interval: time.Hour, Run: second.task()},
		},
	})

	runner.RunOnce(context.Background())

	if first.count() != 1 || second.count() != 1 {
		t.Fatalf("проходы = %d и %d", first.count(), second.count())
	}
}
