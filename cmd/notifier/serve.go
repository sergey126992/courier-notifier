package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	nethttp "net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/observability"
	transport "github.com/sergey126992/courier-notifier/internal/transport/http"
)

// serveHeaderTimeout ограничивает чтение заголовков запроса.
const serveHeaderTimeout = 5 * time.Second

// runServe запускает служебный HTTP-сервер.
func runServe(args []string, _ io.Writer, stderr io.Writer) int {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.SetOutput(stderr)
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

	// Метрики не должны быть пустыми до первого прохода расписания.
	if warmErr := snapshotter.Refresh(ctx); warmErr != nil {
		logger.WarnContext(ctx, "Снимок показателей не собран при старте.",
			slog.String(observability.FieldErrorCode, "metrics-snapshot"))
	}
	go snapshotLoop(ctx, snapshotter, cfg.Metrics.SnapshotInterval, logger)

	if *profiling {
		stopProfiling := startProfiling(ctx, cfg, logger)
		defer stopProfiling()
	}

	preferencesService, preferencesErr := newPreferencesService(cfg, pool)
	if preferencesErr != nil {
		fmt.Fprintln(stderr, preferencesErr)
		return exitUsage
	}

	scenario, scenarioErr := newScenarioForSend(cfg, pool, logger, registry)
	if scenarioErr != nil {
		fmt.Fprintln(stderr, scenarioErr)
		return exitUsage
	}

	dlqService, dlqErr := newDLQService(cfg, pool, logger)
	if dlqErr != nil {
		fmt.Fprintln(stderr, dlqErr)
		return exitUsage
	}

	server := &nethttp.Server{
		Addr: cfg.Addr(),
		Handler: transport.NewRouter(transport.Options{
			Health:          newHealthChecker(cfg, snapshotter, buildVersion),
			Ready:           newReadyChecker(cfg, pool, buildVersion),
			Metrics:         registry,
			Logger:          logger,
			Mode:            routerMode(cfg),
			ProblemTypeBase: cfg.API.ProblemTypeBase,
			APIToken:        cfg.API.Token,
			PageLimit:       cfg.API.PageLimit,
			MaxPageLimit:    cfg.API.MaxPageLimit,
			RequestTimeout:  cfg.API.RequestTimeout,
			BodyLimitBytes:  cfg.API.BodyLimitBytes,
			MetricsEnabled:  cfg.API.MetricsEnabled,
			DevMode:         cfg.IsDevelopment(),
			Queries:         pool,
			Notifications:   postgres.NewNotificationRepository(pool),
			PushMessages:    postgres.NewPushRepository(),
			Dlq:             postgres.NewDlqRepository(),
			Retrier:         scenario,
			DlqReplayer:     dlqService,
			Preferences:     preferencesService,
			Links:           newLinkService(cfg, pool),
			Devices:         newDeviceService(cfg, pool),
			Webhook:         newWebhookIfEnabled(cfg, pool, logger),
		}),
		ReadHeaderTimeout: serveHeaderTimeout,
	}

	ctx, correlationID := observability.EnsureCorrelation(ctx)
	logger.InfoContext(ctx, "Сервис запускается.",
		slog.String(observability.FieldStatus, "starting"),
		slog.String(observability.FieldCorrelationID, correlationID))
	logMode(ctx, logger, cfg, "serve")

	if serveErr := transport.Serve(ctx, server, cfg.ShutdownTimeout, logger); serveErr != nil {
		logger.ErrorContext(ctx, "HTTP-сервер завершился с ошибкой.",
			slog.String(observability.FieldErrorCode, "http-server"),
			slog.String(observability.FieldCorrelationID, correlationID))
		return exitFailure
	}

	return exitOK
}
