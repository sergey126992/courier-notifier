package http_test

import (
	"context"
	"encoding/json"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/observability/health"
	transport "github.com/sergey126992/courier-notifier/internal/transport/http"
)

// fakeReporter — подставной источник состояния сервиса.
type fakeReporter struct {
	report health.Report
}

func (f fakeReporter) Report(context.Context) health.Report { return f.report }

func newRouter(report health.Report) *gin.Engine {
	return transport.NewRouter(transport.Options{
		Health:          fakeReporter{report: report},
		Mode:            gin.TestMode,
		ProblemTypeBase: "https://notifier.local/problems",
	})
}

func healthyReport() health.Report {
	return health.Report{
		Status: health.StatusOK,
		Checks: []health.CheckResult{
			{Name: "contracts", Status: health.CheckOK},
			{Name: "database", Status: health.CheckOK},
			{Name: "broker", Status: health.CheckOK},
		},
		GeneratedAt: time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC),
	}
}

func degradedReport() health.Report {
	return health.Report{
		Status: health.StatusDegraded,
		Checks: []health.CheckResult{
			{Name: "contracts", Status: health.CheckOK},
			{Name: "database", Status: health.CheckError, Reason: health.ReasonUnavailable},
			{Name: "broker", Status: health.CheckOK},
		},
		GeneratedAt: time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC),
	}
}

func doRequest(router *gin.Engine, path string) *httptest.ResponseRecorder {
	request := httptest.NewRequestWithContext(context.Background(), nethttp.MethodGet, path, nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

func TestHealthHealthy(t *testing.T) {
	t.Parallel()

	recorder := doRequest(newRouter(healthyReport()), "/health")

	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("код = %d", recorder.Code)
	}

	var body struct {
		Status      string            `json:"status"`
		Checks      map[string]string `json:"checks"`
		GeneratedAt time.Time         `json:"generated_at"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("тело не является JSON: %v", err)
	}
	if body.Status != "ok" {
		t.Errorf("статус = %q", body.Status)
	}
	if len(body.Checks) != 3 || body.Checks["database"] != "ok" {
		t.Errorf("проверки = %v", body.Checks)
	}
	if body.GeneratedAt.IsZero() {
		t.Error("момент формирования не заполнен")
	}
}

func TestHealthDegraded(t *testing.T) {
	t.Parallel()

	recorder := doRequest(newRouter(degradedReport()), "/health")

	if recorder.Code != nethttp.StatusServiceUnavailable {
		t.Fatalf("код = %d", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), `"database":"error"`) {
		t.Errorf("в перечне проверок нет отказа: %s", recorder.Body.String())
	}
}

func TestHealthHasNoPersonalData(t *testing.T) {
	t.Parallel()

	recorder := doRequest(newRouter(degradedReport()), "/health")
	body := strings.ToLower(recorder.Body.String())

	for _, forbidden := range []string{"@", "token", "password", "dsn", "amqp://", "postgres://"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("в ответе найдено %q: %s", forbidden, recorder.Body.String())
		}
	}
}

func TestReadyWithoutDetails(t *testing.T) {
	t.Parallel()

	recorder := doRequest(newRouter(healthyReport()), "/ready")

	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("код = %d", recorder.Code)
	}

	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("тело не является JSON: %v", err)
	}
	if body["status"] != "ready" {
		t.Errorf("статус = %v", body["status"])
	}
	if _, ok := body["checks"]; ok {
		t.Errorf("/ready не должен раскрывать проверки: %s", recorder.Body.String())
	}
}

func TestReadyDegraded(t *testing.T) {
	t.Parallel()

	recorder := doRequest(newRouter(degradedReport()), "/ready")

	if recorder.Code != nethttp.StatusServiceUnavailable {
		t.Fatalf("код = %d", recorder.Code)
	}
	if strings.Contains(recorder.Body.String(), "database") {
		t.Errorf("/ready не должен раскрывать зависимости: %s", recorder.Body.String())
	}
}

func TestRequestIDEchoed(t *testing.T) {
	t.Parallel()

	router := newRouter(healthyReport())
	request := httptest.NewRequestWithContext(context.Background(), nethttp.MethodGet, "/health", nil)
	request.Header.Set(transport.HeaderRequestID, "req-0123456789abcdef")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if got := recorder.Header().Get(transport.HeaderRequestID); got != "req-0123456789abcdef" {
		t.Fatalf("идентификатор запроса = %q", got)
	}
}

func TestInvalidRequestIDReplaced(t *testing.T) {
	t.Parallel()

	router := newRouter(healthyReport())
	request := httptest.NewRequestWithContext(context.Background(), nethttp.MethodGet, "/health", nil)
	request.Header.Set(transport.HeaderRequestID, "bad id with spaces")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	generated := recorder.Header().Get(transport.HeaderRequestID)
	if generated == "bad id with spaces" || !observability.IsValidCorrelationID(generated) {
		t.Fatalf("некорректный идентификатор не заменён: %q", generated)
	}
}

func TestUnknownRouteProblemJSON(t *testing.T) {
	t.Parallel()

	recorder := doRequest(newRouter(healthyReport()), "/unknown")

	if recorder.Code != nethttp.StatusNotFound {
		t.Fatalf("код = %d", recorder.Code)
	}
	if contentType := recorder.Header().Get("Content-Type"); contentType != transport.ProblemContentType {
		t.Fatalf("тип содержимого = %q", contentType)
	}

	var problem transport.Problem
	if err := json.Unmarshal(recorder.Body.Bytes(), &problem); err != nil {
		t.Fatalf("тело не является problem+json: %v", err)
	}
	if problem.Status != nethttp.StatusNotFound {
		t.Errorf("статус ошибки = %d", problem.Status)
	}
	if problem.Type != "https://notifier.local/problems/NOT_FOUND" {
		t.Errorf("тип ошибки = %q", problem.Type)
	}
}
