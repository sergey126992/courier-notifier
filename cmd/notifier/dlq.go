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
	"github.com/sergey126992/courier-notifier/internal/infra/amqp"
	"github.com/sergey126992/courier-notifier/internal/observability"
)

// runDLQ обслуживает аварийную очередь брокера.
//
// Поддерживается возврат сообщений в основной обмен: отдельной модели
// разбора у аварийной очереди нет.
func runDLQ(args []string, _ io.Writer, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "использование: notifier dlq redrive [--limit N]")
		return exitUsage
	}

	if args[0] != "redrive" {
		fmt.Fprintln(stderr, "неизвестная операция dlq; ожидается redrive")
		return exitUsage
	}

	flags := flag.NewFlagSet("dlq redrive", flag.ContinueOnError)
	flags.SetOutput(stderr)
	limit := flags.Int("limit", 0, "предел сообщений за один возврат")

	if err := flags.Parse(args[1:]); err != nil {
		return exitUsage
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}

	batch := *limit
	if batch < 1 {
		batch = cfg.DLQ.RedriveBatch
	}

	logger := newLogger(stderr, cfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctx, correlationID := observability.EnsureCorrelation(ctx)
	logger.InfoContext(ctx, "Возврат из аварийной очереди запускается.",
		slog.String(observability.FieldCorrelationID, correlationID))

	supervisor := newBrokerSupervisor(cfg, logger)
	redriver := amqp.NewRedriver(cfg.Broker, supervisor, logger)

	redriven, redriveErr := redriver.Redrive(ctx, batch)
	if redriveErr != nil {
		logger.ErrorContext(ctx, "Возврат из аварийной очереди не выполнен.",
			slog.String(observability.FieldErrorCode, "dlq-redrive"))
	}

	fmt.Fprintf(stderr, "возвращено: %d\n", redriven)

	if redriveErr != nil {
		return exitUnavailable
	}

	return exitOK
}
