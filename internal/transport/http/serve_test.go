package http_test

import (
	"context"
	"io"
	"net"
	nethttp "net/http"
	"testing"
	"time"

	transport "github.com/sergey126992/courier-notifier/internal/transport/http"
)

func TestServeStopsByContextAndFinishesRequest(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	release := make(chan struct{})

	mux := nethttp.NewServeMux()
	mux.HandleFunc("/slow", func(w nethttp.ResponseWriter, r *nethttp.Request) {
		close(started)
		<-release
		w.WriteHeader(nethttp.StatusOK)
	})

	listener, err := newLocalListener()
	if err != nil {
		t.Fatalf("адрес сервера: %v", err)
	}

	addr := listener.Addr().String()
	listener.Close()

	server := &nethttp.Server{Handler: mux, Addr: addr, ReadHeaderTimeout: time.Second}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- transport.Serve(ctx, server, 5*time.Second, nil)
	}()

	// Сервер поднимается на том же адресе: ждём готовности без ожидания по времени.
	client := &nethttp.Client{Timeout: 5 * time.Second}
	requireResponse(t, client, "http://"+addr+"/slow", started)

	// Остановка приходит во время запроса: сервер обязан его завершить.
	cancel()
	close(release)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("остановка сервера: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("сервер не остановился")
	}

	if err := getResponse(client, "http://"+addr+"/slow"); err == nil {
		t.Error("после остановки сервер принимает запросы")
	}
}

func TestServeReturnsErrorWhenPortBusy(t *testing.T) {
	t.Parallel()

	listener, err := newLocalListener()
	if err != nil {
		t.Fatalf("адрес сервера: %v", err)
	}
	defer func() {
		_ = listener.Close()
	}()

	server := &nethttp.Server{Handler: nethttp.NewServeMux(), ReadHeaderTimeout: time.Second}
	server.Addr = listener.Addr().String()

	if err := transport.Serve(context.Background(), server, time.Second, nil); err == nil {
		t.Fatal("занятый адрес должен давать ошибку")
	}
}

// newLocalListener открывает слушатель на свободном порту.
func newLocalListener() (net.Listener, error) {
	var config net.ListenConfig
	return config.Listen(context.Background(), "tcp", "127.0.0.1:0")
}

// getResponse выполняет запрос и закрывает тело: важна только реакция сервера.
func getResponse(client *nethttp.Client, url string) error {
	request, err := nethttp.NewRequestWithContext(context.Background(), nethttp.MethodGet, url, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, response.Body)

	return response.Body.Close()
}

// requireResponse дожидается начала обработки запроса сервером.
//
// Обработчик намеренно не отвечает сразу, поэтому запрос уходит в отдельную
// горутину, а ожидание идёт по сигналу самого обработчика.
func requireResponse(t *testing.T, client *nethttp.Client, url string, started <-chan struct{}) {
	t.Helper()

	failures := make(chan error, 1)
	deadline := time.Now().Add(5 * time.Second)

	for {
		go func() {
			if err := getResponse(client, url); err != nil {
				failures <- err
			}
		}()

		select {
		case <-started:
			return
		case err := <-failures:
			// Сервер мог ещё не начать слушать адрес: повторяем, пока есть время.
			if time.Now().After(deadline) {
				t.Fatalf("запрос не дошёл до сервера: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("сервер не начал обработку")
		}
	}
}
