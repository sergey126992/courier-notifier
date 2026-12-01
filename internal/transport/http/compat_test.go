package http_test

import (
	"encoding/json"
	nethttp "net/http"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability/health"
	"github.com/sergey126992/courier-notifier/internal/ports"
	transport "github.com/sergey126992/courier-notifier/internal/transport/http"
)

// Тесты этого файла проверяют совместимость служебного интерфейса с ожиданиями
// страниц монолита: администратор видит те же поля и коды, что и раньше.
// Адреса страниц монолита меняются только конфигурацией окружения.

// decodeObject разбирает тело ответа в карту полей.
func decodeObject(t *testing.T, recorder interface {
	Result() *nethttp.Response
},
) map[string]any {
	t.Helper()

	response := recorder.Result()
	defer func() {
		_ = response.Body.Close()
	}()

	var value map[string]any
	if err := json.NewDecoder(response.Body).Decode(&value); err != nil {
		t.Fatalf("тело ответа не разбирается: %v", err)
	}

	return value
}

// requireFields проверяет наличие полей в объекте.
func requireFields(t *testing.T, object map[string]any, fields []string, what string) {
	t.Helper()

	for _, field := range fields {
		if _, ok := object[field]; !ok {
			t.Errorf("%s: в ответе нет поля %q", what, field)
		}
	}
}

// TestDlqListMatchesMonolithPage проверяет страницу списка необработанных.
func TestDlqListMatchesMonolithPage(t *testing.T) {
	t.Parallel()

	record := ports.DlqRecord{
		ID:             7,
		NotificationID: 42,
		EventID:        domain.EventID("4f9c4a2e-6b1d-4a3f-9c1e-2b3d4e5f6a7b"),
		EventType:      domain.EventTypeOrderCreated,
		Channel:        domain.ChannelEmail,
		State:          domain.DlqStateOpen,
		Attempts:       3,
		ReplayCount:    0,
		FailedAt:       time.Date(2026, time.November, 22, 12, 0, 0, 0, time.UTC),
	}

	router := newAPIRouter(t, func(options *transport.Options) {
		options.Dlq = &fakeDlq{rows: []ports.DlqRecord{record}}
	})

	recorder := doCall(router, nethttp.MethodGet, "/api/v1/dlq?state=open", "", testToken)
	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("код = %d, тело: %s", recorder.Code, recorder.Body.String())
	}

	page := decodeObject(t, recorder)
	requireFields(t, page, []string{"data", "next_cursor"}, "страница DLQ")

	rows, ok := page["data"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("строк в ответе = %v", page["data"])
	}

	item, ok := rows[0].(map[string]any)
	if !ok {
		t.Fatalf("строка ответа = %v", rows[0])
	}

	requireFields(t, item, []string{
		"id", "notification_id", "event_id", "event_type", "order_id",
		"channel", "state", "error_class", "error_code", "attempts", "replay_count", "failed_at",
	}, "строка DLQ")

	if item["state"] != "open" || item["channel"] != "email" {
		t.Errorf("состояние и канал = %v/%v", item["state"], item["channel"])
	}
}

// TestPushSimulatorPageMatchesMonolith проверяет журнал тестового push.
func TestPushSimulatorPageMatchesMonolith(t *testing.T) {
	t.Parallel()

	router := newAPIRouter(t, func(options *transport.Options) {
		options.PushMessages = &fakePush{rows: []ports.PushRecord{{
			ID:       5,
			Template: domain.TemplateOrderDeliveredPush,
			Body:     "Заказ 101 доставлен",
		}}}
	})

	recorder := doCall(router, nethttp.MethodGet, "/api/v1/push-messages", "", testToken)
	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("код = %d, тело: %s", recorder.Code, recorder.Body.String())
	}

	page := decodeObject(t, recorder)
	requireFields(t, page, []string{"data", "next_cursor"}, "страница push")

	rows, ok := page["data"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("строк в ответе = %v", page["data"])
	}

	item, ok := rows[0].(map[string]any)
	if !ok {
		t.Fatalf("строка ответа = %v", rows[0])
	}

	requireFields(t, item, []string{"id", "notification_id", "template", "body", "sent_at"}, "строка push")
}

// TestRetryPageMatchesMonolith проверяет повтор уведомления со страницы.
func TestRetryPageMatchesMonolith(t *testing.T) {
	t.Parallel()

	router := newAPIRouter(t, nil)

	recorder := doCall(router, nethttp.MethodPost, "/api/v1/notifications/7/retry", "", testToken)
	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("код = %d, тело: %s", recorder.Code, recorder.Body.String())
	}

	notification := decodeObject(t, recorder)
	requireFields(t, notification, []string{
		"id", "event_id", "recipient_id", "channel", "event_type", "template",
		"status", "attempts", "error_code", "created_at", "updated_at", "sent_at",
	}, "строка уведомления")
}

// TestDlqReplayPageMatchesMonolith проверяет повтор записи очереди отказов.
func TestDlqReplayPageMatchesMonolith(t *testing.T) {
	t.Parallel()

	router := newAPIRouter(t, nil)

	recorder := doCall(router, nethttp.MethodPost, "/api/v1/dlq/3/replay", "", testToken)
	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("код = %d, тело: %s", recorder.Code, recorder.Body.String())
	}

	entry := decodeObject(t, recorder)
	requireFields(t, entry, []string{"id", "notification_id", "state", "replay_count", "last_replayed_at"}, "повтор DLQ")

	if entry["state"] != "replayed" {
		t.Errorf("состояние после повтора = %v", entry["state"])
	}
}

// TestUnavailableServiceGivesProblemJSON проверяет отказ недоступного сервиса.
func TestUnavailableServiceGivesProblemJSON(t *testing.T) {
	t.Parallel()

	router := newAPIRouter(t, func(options *transport.Options) {
		options.RequestTimeout = 20 * time.Millisecond
		options.Notifications = &fakeJournal{block: true}
	})

	recorder := doCall(router, nethttp.MethodGet, "/api/v1/notifications", "", testToken)
	if recorder.Code != nethttp.StatusServiceUnavailable {
		t.Fatalf("код = %d, тело: %s", recorder.Code, recorder.Body.String())
	}

	problem := decodeProblem(t, recorder)
	if problem.Code != "SERVICE_UNAVAILABLE" {
		t.Errorf("код причины = %q", problem.Code)
	}

	// Внутренних текстов и подробностей в отказе нет.
	body := strings.ToLower(recorder.Body.String())
	for _, forbidden := range []string{"goroutine", "deadline", "context", "sql", "amqp"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("отказ раскрывает подробности %q: %s", forbidden, recorder.Body.String())
		}
	}
}

// TestHealthReportsActiveMode проверяет вывод режима в состоянии сервиса.
func TestHealthReportsActiveMode(t *testing.T) {
	t.Parallel()

	report := healthyReport()
	report.Mode = health.Mode{SenderEnabled: false, PublishReverseEvents: false}
	report.Version = "1.0.0"

	router := newAPIRouter(t, func(options *transport.Options) {
		options.Health = fakeReporter{report: report}
	})

	recorder := doCall(router, nethttp.MethodGet, "/health", "", "")
	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("код = %d", recorder.Code)
	}

	body := decodeObject(t, recorder)
	mode, ok := body["mode"].(map[string]any)
	if !ok {
		t.Fatalf("в ответе нет режима: %s", recorder.Body.String())
	}

	if mode["sender_enabled"] != false || mode["publish_reverse_events"] != false {
		t.Errorf("режим в ответе = %v", mode)
	}
	if body["version"] != "1.0.0" {
		t.Errorf("версия в ответе = %v", body["version"])
	}

	// В состоянии только флаги: ни адресов, ни токенов.
	text := strings.ToLower(recorder.Body.String())
	for _, forbidden := range []string{"@", "amqp://", "postgres://", "token"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("ответ состояния раскрывает %q: %s", forbidden, recorder.Body.String())
		}
	}
}
