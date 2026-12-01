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

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/observability"
)

// runOutbox публикует накопленные обратные события.
//
// Без флагов работает циклом; --once выполняет один проход. Отметка
// о публикации ставится только после подтверждения брокера.
func runOutbox(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("outbox", flag.ContinueOnError)
	flags.SetOutput(stderr)
	once := flags.Bool("once", false, "один проход публикатора")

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
	logger.InfoContext(ctx, "Публикатор Outbox запускается.",
		slog.String(observability.FieldCorrelationID, correlationID))
	logMode(ctx, logger, cfg, "outbox")

	pool, poolErr := postgres.NewPool(ctx, cfg.DatabaseDSN, cfg.Database)
	if poolErr != nil {
		logger.ErrorContext(ctx, "База данных недоступна.",
			slog.String(observability.FieldErrorCode, "database"))
		return exitUnavailable
	}
	defer pool.Close()

	publisher, buildErr := newOutboxPublisher(cfg, pool, logger)
	if buildErr != nil {
		fmt.Fprintln(stderr, buildErr)
		return exitUsage
	}

	if *once {
		summary, runErr := publisher.RunOnce(ctx)
		if runErr != nil {
			logger.ErrorContext(ctx, "Проход публикации не выполнен.",
				slog.String(observability.FieldErrorCode, "outbox-pass"))
			return exitUnavailable
		}
		fmt.Fprintf(stdout, "взято: %d, опубликовано: %d, ошибок: %d\n",
			summary.Claimed, summary.Published, summary.Failed)
		return exitOK
	}

	if runErr := publisher.Run(ctx); runErr != nil {
		logger.ErrorContext(ctx, "Публикатор Outbox остановлен с ошибкой.",
			slog.String(observability.FieldErrorCode, "outbox-loop"))
		return exitFailure
	}

	return exitOK
}
