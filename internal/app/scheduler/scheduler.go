// Package scheduler запускает регулярные задачи сервиса.
//
// Расписание не дублирует логику процессов: оно по своим интервалам вызывает
// проход отправки, публикации обратных событий, очистки по срокам и снимка
// тяжёлых показателей. Пауза задачи изолирована: сбой одной задачи не
// останавливает остальные, а паника ограничена её рамками.
package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Task — одна регулярная задача расписания.
type Task struct {
	// Name — техническое имя задачи для журнала.
	Name string
	// Interval — пауза между проходами.
	Interval time.Duration
	// Run выполняет один проход.
	Run func(ctx context.Context) error
	// Immediate — выполнить проход сразу при запуске.
	Immediate bool
}

// Options — настройки расписания.
type Options struct {
	// Tasks — задачи в порядке запуска.
	Tasks []Task
	// Clock — источник текущего времени.
	Clock ports.Clock
	// Wake — источник пробуждений; nil включает собственный таймер.
	Wake <-chan time.Time
	// Logger — журнал расписания.
	Logger *slog.Logger
}

// Scheduler выполняет задачи по интервалам до отмены контекста.
type Scheduler struct {
	tasks  []entry
	clock  ports.Clock
	wake   <-chan time.Time
	logger *slog.Logger
}

// entry — задача с моментом следующего запуска.
type entry struct {
	task Task
	next time.Time
}

// New собирает расписание.
func New(options Options) *Scheduler {
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	clock := options.Clock
	now := time.Now()
	if clock != nil {
		now = clock.Now()
	}

	entries := make([]entry, 0, len(options.Tasks))
	for _, task := range options.Tasks {
		if task.Interval <= 0 || task.Run == nil {
			continue
		}

		next := now.Add(task.Interval)
		if task.Immediate {
			next = now
		}

		entries = append(entries, entry{task: task, next: next})
	}

	return &Scheduler{tasks: entries, clock: clock, wake: options.Wake, logger: logger}
}

// Run выполняет задачи до отмены контекста.
//
// Текущий проход не прерывается сигналом остановки: начатая пачка доводится до
// конца, а следующий проход уже не запускается.
func (s *Scheduler) Run(ctx context.Context) error {
	if len(s.tasks) == 0 {
		<-ctx.Done()
		return nil
	}

	ticker := time.NewTicker(s.tickInterval())
	defer ticker.Stop()

	s.logger.InfoContext(ctx, "Расписание запущено.",
		slog.String(observability.FieldStatus, "started"))

	// Задачи с немедленным первым проходом выполняются до первого пробуждения.
	s.runDue(ctx)
	if ctx.Err() != nil {
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			s.logger.InfoContext(context.WithoutCancel(ctx), "Расписание остановлено.",
				slog.String(observability.FieldStatus, "stopped"))
			return nil
		case <-s.wakeChannel(ticker):
		}

		s.runDue(ctx)
		if ctx.Err() != nil {
			return nil
		}
	}
}

// RunOnce выполняет каждый проход по одному разу: используется проверками.
func (s *Scheduler) RunOnce(ctx context.Context) {
	for _, item := range s.tasks {
		s.run(ctx, item.task)
	}
}

// runDue выполняет задачи, срок которых наступил.
func (s *Scheduler) runDue(ctx context.Context) {
	now := s.now()

	for index := range s.tasks {
		item := &s.tasks[index]
		if now.Before(item.next) {
			continue
		}

		s.run(ctx, item.task)
		if ctx.Err() != nil {
			return
		}

		// Следующий запуск отсчитывается от текущего момента: пропущенные
		// проходы не копятся в очередь.
		item.next = s.now().Add(item.task.Interval)
	}
}

// run выполняет задачу и изолирует её сбой.
func (s *Scheduler) run(ctx context.Context, task Task) {
	if ctx.Err() != nil {
		return
	}

	started := s.now()
	err := safeRun(ctx, task)

	duration := s.now().Sub(started)

	attrs := []any{
		slog.String(observability.FieldStatus, "done"),
		slog.String(observability.FieldRoute, task.Name),
		slog.Int64(observability.FieldDurationMS, duration.Milliseconds()),
	}

	switch {
	case err != nil:
		s.logger.WarnContext(context.WithoutCancel(ctx), "Задача расписания завершилась ошибкой.",
			slog.String(observability.FieldStatus, "failed"),
			slog.String(observability.FieldRoute, task.Name),
			slog.String(observability.FieldErrorCode, "scheduler-task"))
	default:
		s.logger.InfoContext(context.WithoutCancel(ctx), "Задача расписания выполнена.", attrs...)
	}
}

// safeRun выполняет проход, превращая панику в ошибку.
func safeRun(ctx context.Context, task Task) (err error) {
	defer func() {
		if recover() != nil {
			err = errPanic
		}
	}()

	return task.Run(ctx)
}

// tickInterval возвращает паузу собственного таймера.
//
// Таймер просыпается чаще самой частой задачи, чтобы расписание не зависело
// от точности одного интервала.
func (s *Scheduler) tickInterval() time.Duration {
	shortest := s.tasks[0].task.Interval
	for _, item := range s.tasks[1:] {
		if item.task.Interval < shortest {
			shortest = item.task.Interval
		}
	}

	if shortest <= 0 {
		return time.Second
	}

	return shortest
}

// wakeChannel выбирает источник пробуждений.
func (s *Scheduler) wakeChannel(ticker *time.Ticker) <-chan time.Time {
	if s.wake != nil {
		return s.wake
	}

	return ticker.C
}

// now возвращает текущий момент по часам расписания.
func (s *Scheduler) now() time.Time {
	if s.clock != nil {
		return s.clock.Now()
	}

	return time.Now()
}
