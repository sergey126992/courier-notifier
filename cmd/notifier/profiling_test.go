package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	nethttp "net/http"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/config"
)

// freeAddr возвращает свободный адрес на локальном интерфейсе.
func freeAddr(t *testing.T) string {
	t.Helper()

	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("свободный порт не получен: %v", err)
	}

	addr := listener.Addr().String()
	if closeErr := listener.Close(); closeErr != nil {
		t.Fatalf("порт не освобождён: %v", closeErr)
	}

	return addr
}

// dialLocal проверяет доступность адреса коротким соединением.
func dialLocal(addr string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: 100 * time.Millisecond}
	return dialer.DialContext(context.Background(), "tcp", addr)
}

// requireListener ждёт, пока адрес начнёт принимать соединения.
func requireListener(t *testing.T, addr string) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := dialLocal(addr)
		if err == nil {
			_ = conn.Close()
			return
		}
	}

	t.Fatalf("адрес %s не слушается", addr)
}

// requireNoListener ждёт, пока адрес перестанет принимать соединения.
func requireNoListener(t *testing.T, addr string) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := dialLocal(addr)
		if err != nil {
			return
		}
		_ = conn.Close()
	}

	t.Fatalf("адрес %s всё ещё слушается", addr)
}

func TestProfilingServerOnlyByExplicitStart(t *testing.T) {
	t.Parallel()

	addr := freeAddr(t)
	cfg := &config.Config{Profiling: config.ProfilingConfig{Addr: addr}}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	// Без явного запуска порт профилирования не слушается.
	requireNoListener(t, addr)

	stop := startProfiling(context.Background(), cfg, logger)
	requireListener(t, addr)

	client := &nethttp.Client{Timeout: time.Second}
	request, err := nethttp.NewRequestWithContext(context.Background(), nethttp.MethodGet, "http://"+addr+"/debug/pprof/", nil)
	if err != nil {
		t.Fatalf("запрос профилирования: %v", err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("запрос профилирования: %v", err)
	}
	defer func() {
		_ = response.Body.Close()
	}()

	if response.StatusCode != nethttp.StatusOK {
		t.Fatalf("код профилирования = %d", response.StatusCode)
	}

	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("тело профилирования не прочитано: %v", err)
	}
	if len(body) == 0 {
		t.Error("страница профилирования пуста")
	}

	stop()
	requireNoListener(t, addr)
}
