package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// runSend запускает отправку уведомлений.
//
// Без флагов работает поллером: берёт пачку готовых строк и отправляет
// каждую отдельной попыткой. --once выполняет один проход, --id отправляет
// указанную строку.
func runSend(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("send", flag.ContinueOnError)
	flags.SetOutput(stderr)
	once := flags.Bool("once", false, "один проход поллера")
	identifier := flags.Int64("id", 0, "идентификатор уведомления")

	if err := flags.Parse(args); err != nil {
		return exitUsage
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}

	if *identifier < 0 {
		fmt.Fprintln(stderr, "идентификатор уведомления должен быть положительным")
		return exitUsage
	}

	logger := newLogger(stderr, cfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctx, correlationID := observability.EnsureCorrelation(ctx)
	logger.InfoContext(ctx, "Отправка запускается.",
		slog.String(observability.FieldCorrelationID, correlationID))
	logMode(ctx, logger, cfg, "send")

	pool, poolErr := postgres.NewPool(ctx, cfg.DatabaseDSN, cfg.Database)
	if poolErr != nil {
		logger.ErrorContext(ctx, "База данных недоступна.",
			slog.String(observability.FieldErrorCode, "database"))
		return exitUnavailable
	}
	defer pool.Close()

	poller, scenario, buildErr := newSendStack(cfg, pool, logger, newMetrics(cfg))
	if buildErr != nil {
		fmt.Fprintln(stderr, buildErr)
		return exitUsage
	}

	if *identifier > 0 {
		status, sendErr := scenario.Send(ctx, domain.NotificationID(*identifier))
		if sendErr != nil {
			if errors.Is(sendErr, ports.ErrNotFound) {
				fmt.Fprintln(stderr, "уведомление не найдено")
				return exitFailure
			}
			logger.ErrorContext(ctx, "Отправка не выполнена.",
				slog.String(observability.FieldErrorCode, "send"))
			return exitFailure
		}
		fmt.Fprintln(stdout, status.String())
		return exitOK
	}

	if *once {
		summary, runErr := poller.RunOnce(ctx)
		if runErr != nil {
			logger.ErrorContext(ctx, "Проход отправки не выполнен.",
				slog.String(observability.FieldErrorCode, "send-pass"))
			return exitUnavailable
		}
		fmt.Fprintf(stdout, "взято: %d, отправлено: %d, повтор: %d, отказ: %d, ошибок: %d\n",
			summary.Claimed, summary.Sent, summary.Retried, summary.Failed, summary.Errors)
		return exitOK
	}

	if runErr := poller.Run(ctx); runErr != nil {
		logger.ErrorContext(ctx, "Поллер отправки остановлен с ошибкой.",
			slog.String(observability.FieldErrorCode, "send-loop"))
		return exitFailure
	}

	return exitOK
}
