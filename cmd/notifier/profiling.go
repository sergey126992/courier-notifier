package main

import (
	"context"
	"log/slog"
	nethttp "net/http"
	nethttppprof "net/http/pprof"
	"time"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/observability/metrics"
)

// startProfiling поднимает отдельный сервер профилирования.
//
// Сервер слушает собственный порт и не входит в основной маршрут: без явного
// флага подробный разбор недоступен.
func startProfiling(ctx context.Context, cfg *config.Config, logger *slog.Logger) func() {
	mux := nethttp.NewServeMux()
	mux.HandleFunc("/debug/pprof/", nethttppprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", nethttppprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", nethttppprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", nethttppprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", nethttppprof.Trace)

	server := &nethttp.Server{
		Addr:              cfg.Profiling.Addr,
		Handler:           mux,
		ReadHeaderTimeout: serveHeaderTimeout,
	}

	go func() {
		logger.InfoContext(context.WithoutCancel(ctx), "Сервер профилирования запущен.",
			slog.String(observability.FieldStatus, "started"),
			slog.String(observability.FieldRoute, "pprof"))

		if err := server.ListenAndServe(); err != nil && err != nethttp.ErrServerClosed {
			logger.ErrorContext(context.WithoutCancel(ctx), "Сервер профилирования остановлен.",
				slog.String(observability.FieldErrorCode, "pprof-server"))
		}
	}()

	return func() {
		_ = server.Shutdown(context.Background())
	}
}

// snapshotLoop обновляет тяжёлые показатели по расписанию.
//
// Отдельный проход защищает маршрут метрик: он отдаёт только готовые значения.
func snapshotLoop(ctx context.Context, snapshotter *metrics.Snapshotter, interval time.Duration, logger *slog.Logger) {
	if snapshotter == nil || interval <= 0 {
		return
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := snapshotter.Refresh(ctx); err != nil {
				logger.WarnContext(ctx, "Снимок показателей не обновлён.",
					slog.String(observability.FieldErrorCode, "metrics-snapshot"))
			}
		}
	}
}
