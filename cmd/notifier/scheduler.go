package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/sergey126992/courier-notifier/internal/app/scheduler"
	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/infra/clock"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/observability"
)

// runScheduler запускает регулярные задачи сервиса.
//
// Расписание вызывает уже существующие проходы: отправку пачки, публикацию
// обратных событий, очистку по срокам и снимок показателей. Остановка по
// сигналу дожидается завершения текущего прохода.
func runScheduler(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("scheduler", flag.ContinueOnError)
	flags.SetOutput(stderr)
	once := flags.Bool("once", false, "выполнить каждый проход по одному разу")
	profiling := flags.Bool("pprof", false, "поднять отдельный сервер профилирования")

	if err := flags.Parse(args); err != nil {
		return exitUsage
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}

	logger := newLogger(stderr, cfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctx, correlationID := observability.EnsureCorrelation(ctx)
	logger.InfoContext(ctx, "Расписание запускается.",
		slog.String(observability.FieldCorrelationID, correlationID),
		slog.String(observability.FieldStatus, "starting"))
	logMode(ctx, logger, cfg, "scheduler")

	pool, poolErr := postgres.NewPool(ctx, cfg.DatabaseDSN, cfg.Database)
	if poolErr != nil {
		logger.ErrorContext(ctx, "База данных недоступна.",
			slog.String(observability.FieldErrorCode, "database"))
		return exitUnavailable
	}
	defer pool.Close()

	registry := newMetrics(cfg)
	supervisor := newBrokerSupervisor(cfg, logger)
	snapshotter := newSnapshotter(cfg, pool, registry, supervisor, logger)

	poller, _, stackErr := newSendStack(cfg, pool, logger, registry)
	if stackErr != nil {
		fmt.Fprintln(stderr, stackErr)
		return exitUsage
	}

	publisher, publisherErr := newOutboxPublisher(cfg, pool, logger)
	if publisherErr != nil {
		fmt.Fprintln(stderr, publisherErr)
		return exitUsage
	}

	tasks := newSchedulerTasks(cfg, poller, publisher, newPurger(cfg, pool), snapshotter)
	runner := scheduler.New(scheduler.Options{
		Tasks:  tasks,
		Clock:  clock.New(),
		Logger: logger,
	})

	if *once {
		runner.RunOnce(ctx)
		fmt.Fprintf(stdout, "проходов выполнено: %d\n", len(tasks))
		return exitOK
	}

	if *profiling {
		stopProfiling := startProfiling(ctx, cfg, logger)
		defer stopProfiling()
	}

	if runErr := runner.Run(ctx); runErr != nil {
		logger.ErrorContext(ctx, "Расписание остановлено с ошибкой.",
			slog.String(observability.FieldErrorCode, "scheduler-loop"))
		return exitFailure
	}

	return exitOK
}
