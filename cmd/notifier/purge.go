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
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// runPurge удаляет строки старше сроков хранения из конфигурации.
//
// Очистка — осознанное действие: триггеров и фоновой автоочистки нет.
func runPurge(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("purge", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dryRun := flags.Bool("dry-run", false, "показать объём удаления без изменения данных")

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
	logger.InfoContext(ctx, "Очистка запускается.",
		slog.String(observability.FieldCorrelationID, correlationID))

	pool, poolErr := postgres.NewPool(ctx, cfg.DatabaseDSN, cfg.Database)
	if poolErr != nil {
		logger.ErrorContext(ctx, "База данных недоступна.",
			slog.String(observability.FieldErrorCode, "database"))
		return exitUnavailable
	}
	defer pool.Close()

	purger := newPurger(cfg, pool)

	var counts ports.PurgeCounts
	var purgeErr error
	if *dryRun {
		// Сухой прогон только считает: данные остаются на месте.
		counts, purgeErr = purger.Preview(ctx)
	} else {
		counts, purgeErr = purger.Purge(ctx)
	}
	if purgeErr != nil {
		logger.ErrorContext(ctx, "Очистка не выполнена.",
			slog.String(observability.FieldErrorCode, "purge"))
		return exitFailure
	}

	if *dryRun {
		fmt.Fprintf(stdout, "сухой прогон, dlq: %d, inbox: %d, notifications: %d, push: %d, dedup: %d\n",
			counts.DLQ, counts.Inbox, counts.Notifications, counts.Push, counts.Dedup)
		return exitOK
	}

	fmt.Fprintf(stdout, "dlq: %d, inbox: %d, notifications: %d, push: %d, dedup: %d\n",
		counts.DLQ, counts.Inbox, counts.Notifications, counts.Push, counts.Dedup)

	return exitOK
}
