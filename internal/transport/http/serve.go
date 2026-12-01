package http

import (
	"context"
	"errors"
	"log/slog"
	nethttp "net/http"
	"time"
)

// Serve запускает HTTP-сервер и останавливает его по отмене контекста,
// ожидая текущие запросы не дольше shutdownTimeout.
func Serve(ctx context.Context, server *nethttp.Server, shutdownTimeout time.Duration, logger *slog.Logger) error {
	failures := make(chan error, 1)

	go func() {
		failures <- server.ListenAndServe()
	}()

	select {
	case err := <-failures:
		if err != nil && !errors.Is(err, nethttp.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		_ = server.Close()
		return err
	}

	if logger != nil {
		logger.Info("HTTP-сервер остановлен.")
	}

	return nil
}
