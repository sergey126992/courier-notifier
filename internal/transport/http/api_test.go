package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/sergey126992/courier-notifier/internal/app/channels"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability/health"
	"github.com/sergey126992/courier-notifier/internal/observability/metrics"
	"github.com/sergey126992/courier-notifier/internal/ports"
	transport "github.com/sergey126992/courier-notifier/internal/transport/http"
)

// testToken — сервисный токен служебных маршрутов в проверках.
const testToken = "service-token-value"

// fakeJournal отдаёт заранее заданные строки журнала.
type fakeJournal struct {
	rows  []domain.Notification
	err   error
	block bool
	calls []ports.NotificationPageFilter
}

func (f *fakeJournal) ListPage(
	ctx context.Context,
	_ ports.Querier,
	filter ports.NotificationPageFilter,
) ([]domain.Notification, error) {
	f.calls = append(f.calls, filter)
	if f.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}

	return f.rows, f.err
}

// fakePush отдаёт заранее заданные строки журнала push.
type fakePush struct {
	rows []ports.PushRecord
	err  error
}

func (f *fakePush) List(context.Context, ports.Querier, *int64, int) ([]ports.PushRecord, error) {
	return f.rows, f.err
}

// fakeDlq отдаёт заранее заданные записи очереди отказов.
type fakeDlq struct {
	rows   []ports.DlqRecord
	err    error
	filter []ports.DlqPageFilter
}

func (f *fakeDlq) ListPage(_ context.Context, _ ports.Querier, filter ports.DlqPageFilter) ([]ports.DlqRecord, error) {
	f.filter = append(f.filter, filter)
	return f.rows, f.err
}

// fakeRetrier возвращает заданный итог ручного повтора.
type fakeRetrier struct {
	notification domain.Notification
	err          error
	ids          []domain.NotificationID
}

func (f *fakeRetrier) RetryManually(_ context.Context, id domain.NotificationID) (domain.Notification, error) {
	f.ids = append(f.ids, id)
	return f.notification, f.err
}

// fakeReplayer возвращает заданный итог повтора записи отказов.
type fakeReplayer struct {
	entry ports.DlqRecord
	err   error
}

func (f *fakeReplayer) Replay(_ context.Context, id int64) (ports.DlqRecord, error) {
	return f.entry, f.err
}

// fakePreferences отдаёт действующие настройки и запоминает сохранённый набор.
type fakePreferences struct {
	effective []domain.EffectivePreference
	saveErr   error
	saved     []domain.PreferenceRequest
	userID    domain.RecipientID
}

func (f *fakePreferences) Effective(
	_ context.Context,
	_ domain.RecipientID,
	_ *domain.RecipientRole,
) ([]domain.EffectivePreference, error) {
	return f.effective, f.saveErr
}

func (f *fakePreferences) Save(
	_ context.Context,
	userID domain.RecipientID,
	rows []domain.PreferenceRequest,
	_ *domain.RecipientRole,
) ([]domain.EffectivePreference, error) {
	f.userID = userID
	f.saved = rows
	if f.saveErr != nil {
		return nil, f.saveErr
	}

	return f.effective, nil
}

// fakeBindings отдаёт привязки Telegram.
type fakeBindings struct {
	bindings []ports.ChannelBindingRecord
	record   ports.ChannelBindingRecord
	pending  bool
	err      error
	revoked  []domain.RecipientID
}

func (f *fakeBindings) Start(context.Context, domain.RecipientID) (channels.LinkStart, error) {
	if f.err != nil {
		return channels.LinkStart{}, f.err
	}

	return channels.LinkStart{
		DeepLink:  "https://t.me/notifier_bot?start=token",
		ExpiresAt: time.Date(2026, time.November, 22, 12, 0, 0, 0, time.UTC),
	}, nil
}

func (f *fakeBindings) Confirm(context.Context, string, string) (ports.ChannelBindingRecord, error) {
	return f.record, f.err
}

func (f *fakeBindings) Revoke(_ context.Context, userID domain.RecipientID) error {
	f.revoked = append(f.revoked, userID)
	return f.err
}

func (f *fakeBindings) Bindings(context.Context, domain.RecipientID) ([]ports.ChannelBindingRecord, error) {
	return f.bindings, f.err
}

func (f *fakeBindings) Pending(context.Context, domain.RecipientID) (bool, error) {
	return f.pending, f.err
}

// fakeDevices отдаёт токены устройств.
type fakeDevices struct {
	view    channels.DeviceTokenView
	created bool
	already bool
	err     error
	input   channels.DeviceInput
}

func (f *fakeDevices) Register(_ context.Context, input channels.DeviceInput) (channels.DeviceTokenView, bool, error) {
	f.input = input
	return f.view, f.created, f.err
}

func (f *fakeDevices) RevokeByID(context.Context, int64) (channels.DeviceTokenView, bool, error) {
	return f.view, f.already, f.err
}

// fakeWebhook отвечает заданным итогом приёма апдейта.
type fakeWebhook struct {
	outcome transport.WebhookOutcome
	secret  []string
}

func (f *fakeWebhook) Serve(_ context.Context, secretHeader string, _ []byte) transport.WebhookOutcome {
	f.secret = append(f.secret, secretHeader)
	return f.outcome
}

// panickingReporter имитирует сбой обработчика для проверки восстановления.
type panickingReporter struct{}

func (panickingReporter) Report(context.Context) health.Report {
	panic("сбой обработчика")
}

// apiOptions собирает зависимости служебного сервера для проверок.
func apiOptions() transport.Options {
	return transport.Options{
		Health:          fakeReporter{report: healthyReport()},
		Mode:            gin.TestMode,
		ProblemTypeBase: "https://notifier.local/problems",
		APIToken:        testToken,
		PageLimit:       2,
		MaxPageLimit:    5,
		RequestTimeout:  2 * time.Second,
		BodyLimitBytes:  512,
		MetricsEnabled:  true,
		Notifications:   &fakeJournal{},
		PushMessages:    &fakePush{},
		Dlq:             &fakeDlq{},
		Retrier:         &fakeRetrier{notification: sampleNotification()},
		DlqReplayer:     &fakeReplayer{entry: sampleDlqRecord()},
		Preferences:     &fakePreferences{effective: samplePreferences()},
		Links:           &fakeBindings{},
		Devices:         &fakeDevices{view: sampleDeviceView()},
		Metrics:         metrics.New(metrics.Options{SendBuckets: []float64{0.1, 1}}),
		Webhook:         &fakeWebhook{},
	}
}

// newAPIRouter собирает маршруты с подставными зависимостями.
func newAPIRouter(t *testing.T, tune func(*transport.Options)) *gin.Engine {
	t.Helper()

	options := apiOptions()
	if tune != nil {
		tune(&options)
	}

	return transport.NewRouter(options)
}

// sampleNotification собирает строку журнала для ответов.
func sampleNotification() domain.Notification {
	created := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)

	return domain.Notification{
		ID:          7,
		EventID:     domain.EventID("4f9c4a2e-6b1d-4a3f-9c1e-2b3d4e5f6a7b"),
		EventType:   domain.EventTypeOrderCreated,
		OrderID:     domain.OrderID("101"),
		RecipientID: 55,
		Role:        domain.RecipientRoleSender,
		Channel:     domain.ChannelEmail,
		Template:    domain.Template("order_created_email"),
		Status:      domain.NotificationStatusCreated,
		Attempts:    1,
		CreatedAt:   created,
		UpdatedAt:   created,
	}
}

// sampleDlqRecord собирает запись очереди отказов для ответов.
func sampleDlqRecord() ports.DlqRecord {
	return ports.DlqRecord{
		ID:             3,
		NotificationID: 7,
		EventID:        domain.EventID("4f9c4a2e-6b1d-4a3f-9c1e-2b3d4e5f6a7b"),
		EventType:      domain.EventTypeOrderCreated,
		Channel:        domain.ChannelEmail,
		State:          domain.DlqStateReplayed,
		Attempts:       2,
		ReplayCount:    1,
		FailedAt:       time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC),
	}
}

// samplePreferences собирает действующие настройки для ответов.
func samplePreferences() []domain.EffectivePreference {
	return []domain.EffectivePreference{
		{
			EventType: domain.EventTypeOrderCreated,
			Channels:  []domain.Channel{domain.ChannelEmail},
			Source:    domain.PreferenceSourceDefault,
			Locale:    domain.LocaleRU,
		},
	}
}

// sampleDeviceView собирает токен устройства для ответов.
func sampleDeviceView() channels.DeviceTokenView {
	return channels.DeviceTokenView{
		ID:          11,
		UserID:      55,
		Platform:    "android",
		Fingerprint: "1234abcd",
		Locale:      domain.LocaleRU,
		AppVersion:  "1.2.3",
		LastSeenAt:  time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC),
	}
}

// doCall выполняет запрос к служебному серверу.
func doCall(router *gin.Engine, method, path, body, token string) *httptest.ResponseRecorder {
	var payload *strings.Reader
	if body == "" {
		payload = strings.NewReader("")
	} else {
		payload = strings.NewReader(body)
	}

	request := httptest.NewRequestWithContext(context.Background(), method, path, payload)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	return recorder
}

// decodeProblem разбирает тело ошибки единого формата.
func decodeProblem(t *testing.T, recorder *httptest.ResponseRecorder) transport.Problem {
	t.Helper()

	if contentType := recorder.Header().Get("Content-Type"); contentType != transport.ProblemContentType {
		t.Fatalf("тип содержимого = %q, тело: %s", contentType, recorder.Body.String())
	}

	var problem transport.Problem
	if err := json.Unmarshal(recorder.Body.Bytes(), &problem); err != nil {
		t.Fatalf("тело не является problem+json: %v", err)
	}

	return problem
}

func TestRoutesMatchExpectedSet(t *testing.T) {
	t.Parallel()

	router := newAPIRouter(t, nil)

	got := make([]string, 0, len(router.Routes()))
	for _, route := range router.Routes() {
		got = append(got, route.Method+" "+route.Path)
	}
	sort.Strings(got)

	expected := []string{
		"GET /api/v1/channel-bindings",
		"DELETE /api/v1/channel-bindings/telegram",
		"POST /api/v1/channel-bindings/telegram/confirm",
		"POST /api/v1/channel-bindings/telegram/start",
		"POST /api/v1/device-tokens",
		"DELETE /api/v1/device-tokens/:id",
		"GET /api/v1/dlq",
		"POST /api/v1/dlq/:id/replay",
		"GET /api/v1/notifications",
		"POST /api/v1/notifications/:id/retry",
		"GET /api/v1/preferences",
		"PATCH /api/v1/preferences",
		"GET /api/v1/push-messages",
		"POST /api/v1/telegram/webhook",
		"GET /health",
		"GET /metrics",
		"GET /ready",
	}

	sort.Strings(expected)

	if strings.Join(got, ",") != strings.Join(expected, ",") {
		t.Fatalf("перечень маршрутов = %v", got)
	}
}

func TestWebhookRouteAbsentInPollingMode(t *testing.T) {
	t.Parallel()

	router := newAPIRouter(t, func(options *transport.Options) { options.Webhook = nil })

	recorder := doCall(router, nethttp.MethodPost, "/api/v1/telegram/webhook", "{}", testToken)
	if recorder.Code != nethttp.StatusNotFound {
		t.Fatalf("код = %d", recorder.Code)
	}

	problem := decodeProblem(t, recorder)
	if problem.Code != "NOT_FOUND" {
		t.Errorf("код причины = %q", problem.Code)
	}
}

func TestUnknownRouteAndMethod(t *testing.T) {
	t.Parallel()

	router := newAPIRouter(t, nil)

	missing := doCall(router, nethttp.MethodGet, "/unknown", "", "")
	if missing.Code != nethttp.StatusNotFound {
		t.Fatalf("код неизвестного пути = %d", missing.Code)
	}
	if decodeProblem(t, missing).Code != "NOT_FOUND" {
		t.Errorf("код причины неизвестного пути = %q", decodeProblem(t, missing).Code)
	}

	wrongMethod := doCall(router, nethttp.MethodPost, "/health", "", "")
	if wrongMethod.Code != nethttp.StatusMethodNotAllowed {
		t.Fatalf("код неизвестного метода = %d", wrongMethod.Code)
	}
	if decodeProblem(t, wrongMethod).Code != "METHOD_NOT_ALLOWED" {
		t.Errorf("код причины неизвестного метода = %q", decodeProblem(t, wrongMethod).Code)
	}
}

func TestServiceTokenRequired(t *testing.T) {
	t.Parallel()

	router := newAPIRouter(t, nil)

	absent := doCall(router, nethttp.MethodGet, "/api/v1/notifications", "", "")
	empty := doCall(router, nethttp.MethodGet, "/api/v1/notifications", "", "")
	wrong := doCall(router, nethttp.MethodGet, "/api/v1/notifications", "", "иной-токен")

	request := httptest.NewRequestWithContext(context.Background(), nethttp.MethodGet, "/api/v1/notifications", nil)
	request.Header.Set("Authorization", "Bearer   ")
	bare := httptest.NewRecorder()
	router.ServeHTTP(bare, request)

	for name, recorder := range map[string]*httptest.ResponseRecorder{
		"без заголовка": absent,
		"пустой":        empty,
		"неверный":      wrong,
		"без значения":  bare,
	} {
		if recorder.Code != nethttp.StatusUnauthorized {
			t.Fatalf("%s: код = %d", name, recorder.Code)
		}
		if body := recorder.Body.String(); body != absent.Body.String() {
			t.Errorf("%s: тело отличается: %s", name, body)
		}
	}

	problem := decodeProblem(t, absent)
	if problem.Code != "INVALID_SERVICE_TOKEN" || problem.Status != nethttp.StatusUnauthorized {
		t.Errorf("код причины = %q, статус = %d", problem.Code, problem.Status)
	}
}

func TestServiceTokenAccepted(t *testing.T) {
	t.Parallel()

	journal := &fakeJournal{rows: []domain.Notification{sampleNotification()}}
	router := newAPIRouter(t, func(options *transport.Options) { options.Notifications = journal })

	recorder := doCall(router, nethttp.MethodGet, "/api/v1/notifications", "", testToken)
	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("код = %d, тело: %s", recorder.Code, recorder.Body.String())
	}
	if len(journal.calls) != 1 || journal.calls[0].Limit != 2 {
		t.Fatalf("фильтр = %+v", journal.calls)
	}
}

func TestJournalHasNoPersonalData(t *testing.T) {
	t.Parallel()

	router := newAPIRouter(t, func(options *transport.Options) {
		options.Notifications = &fakeJournal{rows: []domain.Notification{sampleNotification()}}
		options.PushMessages = &fakePush{rows: []ports.PushRecord{{
			ID:       1,
			Template: domain.Template("order_created_push"),
			Body:     "Заказ 101 создан",
		}}}
	})

	for _, path := range []string{"/api/v1/notifications", "/api/v1/push-messages"} {
		recorder := doCall(router, nethttp.MethodGet, path, "", testToken)
		if recorder.Code != nethttp.StatusOK {
			t.Fatalf("%s: код = %d", path, recorder.Code)
		}

		body := strings.ToLower(recorder.Body.String())
		for _, forbidden := range []string{"@", "\"phone\"", "recipient_contacts", "\"token\""} {
			if strings.Contains(body, forbidden) {
				t.Errorf("%s: в ответе найдено %q", path, forbidden)
			}
		}
	}
}

func TestJournalFiltersNarrowSelection(t *testing.T) {
	t.Parallel()

	journal := &fakeJournal{}
	router := newAPIRouter(t, func(options *transport.Options) { options.Notifications = journal })

	path := "/api/v1/notifications?status=sent&channel=push&order_id=101&recipient_id=55" +
		"&from=2026-11-01T00:00:00Z&to=2026-11-23T00:00:00Z&limit=1"
	recorder := doCall(router, nethttp.MethodGet, path, "", testToken)
	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("код = %d, тело: %s", recorder.Code, recorder.Body.String())
	}
	if len(journal.calls) != 1 {
		t.Fatalf("вызовов = %d", len(journal.calls))
	}

	filter := journal.calls[0]
	if filter.Status == nil || filter.Status.String() != "sent" {
		t.Errorf("статус = %v", filter.Status)
	}
	if filter.Channel == nil || filter.Channel.String() != "push" {
		t.Errorf("канал = %v", filter.Channel)
	}
	if filter.OrderID == nil || string(*filter.OrderID) != "101" {
		t.Errorf("заказ = %v", filter.OrderID)
	}
	if filter.RecipientID == nil || filter.RecipientID.Int64() != 55 {
		t.Errorf("получатель = %v", filter.RecipientID)
	}
	if filter.From == nil || filter.To == nil {
		t.Errorf("период = %v..%v", filter.From, filter.To)
	}
	if filter.Limit != 1 {
		t.Errorf("размер страницы = %d", filter.Limit)
	}
}

func TestJournalInvalidParameters(t *testing.T) {
	t.Parallel()

	router := newAPIRouter(t, nil)

	cases := map[string]string{
		"/api/v1/notifications?status=unknown":    "VALIDATION_FAILED",
		"/api/v1/notifications?channel=carrier":   "VALIDATION_FAILED",
		"/api/v1/notifications?order_id=zero":     "VALIDATION_FAILED",
		"/api/v1/notifications?recipient_id=0":    "VALIDATION_FAILED",
		"/api/v1/notifications?from=22.11.2026":   "VALIDATION_FAILED",
		"/api/v1/notifications?limit=99":          "VALIDATION_FAILED",
		"/api/v1/notifications?cursor=not-base64": "INVALID_CURSOR",
		"/api/v1/dlq?state=unknown":               "VALIDATION_FAILED",
	}

	for path, want := range cases {
		recorder := doCall(router, nethttp.MethodGet, path, "", testToken)
		if recorder.Code != nethttp.StatusBadRequest && recorder.Code != nethttp.StatusUnprocessableEntity {
			t.Fatalf("%s: код = %d", path, recorder.Code)
		}
		if code := decodeProblem(t, recorder).Code; code != want {
			t.Errorf("%s: код причины = %q, ожидалось %q", path, code, want)
		}
	}
}

func TestRetryStatuses(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		err  error
		code int
		want string
	}{
		"успех":          {code: nethttp.StatusOK},
		"нет строки":     {err: ports.ErrNotFound, code: nethttp.StatusNotFound, want: "NOT_FOUND"},
		"уже отправлено": {err: domain.ErrAlreadySent, code: nethttp.StatusConflict, want: "NOTIFICATION_ALREADY_SENT"},
		"сбой хранилища": {err: ports.ErrStorage, code: nethttp.StatusInternalServerError, want: "INTERNAL_ERROR"},
	}

	for name, testCase := range cases {
		router := newAPIRouter(t, func(options *transport.Options) {
			options.Retrier = &fakeRetrier{notification: sampleNotification(), err: testCase.err}
		})

		recorder := doCall(router, nethttp.MethodPost, "/api/v1/notifications/7/retry", "", testToken)
		if recorder.Code != testCase.code {
			t.Fatalf("%s: код = %d, тело: %s", name, recorder.Code, recorder.Body.String())
		}
		if testCase.want != "" {
			if code := decodeProblem(t, recorder).Code; code != testCase.want {
				t.Errorf("%s: код причины = %q", name, code)
			}
		}
	}
}

func TestDlqReplayStatuses(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		err  error
		code int
		want string
	}{
		"успех":        {code: nethttp.StatusOK},
		"нет записи":   {err: domain.ErrDlqNotFound, code: nethttp.StatusNotFound, want: "DLQ_ENTRY_NOT_FOUND"},
		"уже разобран": {err: domain.ErrDlqAlreadyResolved, code: nethttp.StatusConflict, want: "DLQ_ENTRY_ALREADY_RESOLVED"},
	}

	for name, testCase := range cases {
		router := newAPIRouter(t, func(options *transport.Options) {
			options.DlqReplayer = &fakeReplayer{entry: sampleDlqRecord(), err: testCase.err}
		})

		recorder := doCall(router, nethttp.MethodPost, "/api/v1/dlq/3/replay", "", testToken)
		if recorder.Code != testCase.code {
			t.Fatalf("%s: код = %d, тело: %s", name, recorder.Code, recorder.Body.String())
		}
		if testCase.want != "" {
			if code := decodeProblem(t, recorder).Code; code != testCase.want {
				t.Errorf("%s: код причины = %q", name, code)
			}
		}
	}
}

func TestPreferencesGetAndPatch(t *testing.T) {
	t.Parallel()

	service := &fakePreferences{effective: samplePreferences()}
	router := newAPIRouter(t, func(options *transport.Options) { options.Preferences = service })

	recorder := doCall(router, nethttp.MethodGet, "/api/v1/preferences?user_id=55", "", testToken)
	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("код = %d, тело: %s", recorder.Code, recorder.Body.String())
	}

	var response struct {
		UserID      int64 `json:"user_id"`
		Preferences []struct {
			EventType string   `json:"event_type"`
			Channels  []string `json:"channels"`
			Source    string   `json:"source"`
		} `json:"preferences"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("тело не является JSON: %v", err)
	}
	if response.UserID != 55 || len(response.Preferences) != 1 {
		t.Fatalf("ответ = %+v", response)
	}
	if response.Preferences[0].Source != "default" {
		t.Errorf("источник = %q", response.Preferences[0].Source)
	}

	body := `{"user_id":55,"role":"sender","preferences":[{"event_type":"order.created","channels":["email"],"locale":"ru"}]}`
	updated := doCall(router, nethttp.MethodPatch, "/api/v1/preferences", body, testToken)
	if updated.Code != nethttp.StatusOK {
		t.Fatalf("код = %d, тело: %s", updated.Code, updated.Body.String())
	}
	if service.userID != 55 || len(service.saved) != 1 {
		t.Fatalf("сохранённый набор = %+v", service.saved)
	}
	if service.saved[0].EventType.String() != "order.created" || len(service.saved[0].Channels) != 1 {
		t.Errorf("строка набора = %+v", service.saved[0])
	}
}

func TestPreferencesValidationErrors(t *testing.T) {
	t.Parallel()

	problems := &domain.PreferenceProblems{Problems: []domain.PreferenceProblem{
		{Row: 0, Field: "channels", Code: domain.ErrorCodePreferenceInvalidChannel},
		{Row: 1, Field: "quiet_hours", Code: domain.ErrorCodePreferenceInvalidQuietHours},
	}}
	router := newAPIRouter(t, func(options *transport.Options) {
		options.Preferences = &fakePreferences{saveErr: problems}
	})

	body := `{"user_id":55,"preferences":[{},{}]}`
	recorder := doCall(router, nethttp.MethodPatch, "/api/v1/preferences", body, testToken)
	if recorder.Code != nethttp.StatusUnprocessableEntity {
		t.Fatalf("код = %d, тело: %s", recorder.Code, recorder.Body.String())
	}

	problem := decodeProblem(t, recorder)
	if problem.Code != "VALIDATION_FAILED" || len(problem.Errors) != 2 {
		t.Fatalf("ошибка = %+v", problem)
	}
	if problem.Errors[0].Field != "channels" || problem.Errors[0].Code != "PREFERENCE_INVALID_CHANNEL" {
		t.Errorf("первое нарушение = %+v", problem.Errors[0])
	}
	if problem.Errors[1].Row == nil || *problem.Errors[1].Row != 1 {
		t.Errorf("номер строки = %v", problem.Errors[1].Row)
	}

	invalidUser := doCall(router, nethttp.MethodPatch, "/api/v1/preferences", `{"preferences":[]}`, testToken)
	if invalidUser.Code != nethttp.StatusUnprocessableEntity {
		t.Fatalf("код без пользователя = %d", invalidUser.Code)
	}

	invalidRole := doCall(router, nethttp.MethodPatch, "/api/v1/preferences",
		`{"user_id":55,"role":"carrier","preferences":[]}`, testToken)
	if invalidRole.Code != nethttp.StatusUnprocessableEntity {
		t.Fatalf("код с неверной ролью = %d", invalidRole.Code)
	}

	missingUser := doCall(router, nethttp.MethodGet, "/api/v1/preferences", "", testToken)
	if missingUser.Code != nethttp.StatusUnprocessableEntity {
		t.Fatalf("код без user_id = %d", missingUser.Code)
	}
}

func TestDeviceTokenEndpoints(t *testing.T) {
	t.Parallel()

	devices := &fakeDevices{view: sampleDeviceView(), created: true}
	router := newAPIRouter(t, func(options *transport.Options) { options.Devices = devices })

	body := `{"user_id":55,"token":"device-token-value","platform":"android","locale":"ru","app_version":"1.2.3"}`
	created := doCall(router, nethttp.MethodPost, "/api/v1/device-tokens", body, testToken)
	if created.Code != nethttp.StatusCreated {
		t.Fatalf("код = %d, тело: %s", created.Code, created.Body.String())
	}
	if devices.input.UserID != 55 || devices.input.Token != "device-token-value" {
		t.Fatalf("вход = %+v", devices.input)
	}
	if strings.Contains(created.Body.String(), "device-token-value") {
		t.Errorf("ответ раскрывает токен: %s", created.Body.String())
	}

	invalid := doCall(router, nethttp.MethodPost, "/api/v1/device-tokens",
		`{"user_id":0,"platform":"symbian"}`, testToken)
	if invalid.Code != nethttp.StatusUnprocessableEntity {
		t.Fatalf("код неверного тела = %d", invalid.Code)
	}
	if problem := decodeProblem(t, invalid); len(problem.Errors) != 3 {
		t.Errorf("нарушений = %d", len(problem.Errors))
	}

	revoked := doCall(router, nethttp.MethodDelete, "/api/v1/device-tokens/11", "", testToken)
	if revoked.Code != nethttp.StatusNoContent {
		t.Fatalf("код отзыва = %d", revoked.Code)
	}

	duplicated := &fakeDevices{view: sampleDeviceView(), already: true}
	router = newAPIRouter(t, func(options *transport.Options) { options.Devices = duplicated })
	repeated := doCall(router, nethttp.MethodDelete, "/api/v1/device-tokens/11", "", testToken)
	if repeated.Code != nethttp.StatusAccepted {
		t.Fatalf("код повторного отзыва = %d", repeated.Code)
	}
}

func TestTelegramBindingEndpoints(t *testing.T) {
	t.Parallel()

	verified := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)
	links := &fakeBindings{
		bindings: []ports.ChannelBindingRecord{{
			UserID:     55,
			Channel:    domain.ChannelTelegram,
			Address:    "1234567890",
			VerifiedAt: &verified,
		}},
		record:  ports.ChannelBindingRecord{UserID: 55, Channel: domain.ChannelTelegram, Address: "1234567890"},
		pending: true,
	}
	router := newAPIRouter(t, func(options *transport.Options) { options.Links = links })

	started := doCall(router, nethttp.MethodPost, "/api/v1/channel-bindings/telegram/start", `{"user_id":55}`, testToken)
	if started.Code != nethttp.StatusCreated {
		t.Fatalf("код выпуска ссылки = %d, тело: %s", started.Code, started.Body.String())
	}

	confirmed := doCall(router, nethttp.MethodPost, "/api/v1/channel-bindings/telegram/confirm",
		`{"token":"link-token","chat_id":"1234567890"}`, testToken)
	if confirmed.Code != nethttp.StatusOK {
		t.Fatalf("код подтверждения = %d, тело: %s", confirmed.Code, confirmed.Body.String())
	}

	badChat := doCall(router, nethttp.MethodPost, "/api/v1/channel-bindings/telegram/confirm",
		`{"token":"link-token","chat_id":"не-число"}`, testToken)
	if badChat.Code != nethttp.StatusUnprocessableEntity {
		t.Fatalf("код неверного чата = %d", badChat.Code)
	}

	listed := doCall(router, nethttp.MethodGet, "/api/v1/channel-bindings?user_id=55", "", testToken)
	if listed.Code != nethttp.StatusOK {
		t.Fatalf("код перечня = %d", listed.Code)
	}
	if body := listed.Body.String(); strings.Contains(body, "1234567890") || strings.Contains(body, "chat_id") {
		t.Errorf("ответ раскрывает адрес чата: %s", body)
	}

	revoked := doCall(router, nethttp.MethodDelete, "/api/v1/channel-bindings/telegram", `{"user_id":55}`, testToken)
	if revoked.Code != nethttp.StatusNoContent {
		t.Fatalf("код отвязки = %d", revoked.Code)
	}
	if len(links.revoked) != 1 || links.revoked[0] != 55 {
		t.Errorf("отвязанные получатели = %v", links.revoked)
	}
}

func TestTelegramWebhookSecret(t *testing.T) {
	t.Parallel()

	forbidden := &fakeWebhook{outcome: transport.WebhookOutcome{Forbidden: true}}
	router := newAPIRouter(t, func(options *transport.Options) { options.Webhook = forbidden })

	recorder := doCall(router, nethttp.MethodPost, "/api/v1/telegram/webhook", "{}", testToken)
	if recorder.Code != nethttp.StatusForbidden {
		t.Fatalf("код = %d", recorder.Code)
	}
	if code := decodeProblem(t, recorder).Code; code != "TELEGRAM_WEBHOOK_SECRET_INVALID" {
		t.Errorf("код причины = %q", code)
	}

	accepted := &fakeWebhook{}
	router = newAPIRouter(t, func(options *transport.Options) { options.Webhook = accepted })
	ok := doCall(router, nethttp.MethodPost, "/api/v1/telegram/webhook", "{}", testToken)
	if ok.Code != nethttp.StatusOK {
		t.Fatalf("код принятого апдейта = %d", ok.Code)
	}
}

func TestPanicRecovered(t *testing.T) {
	t.Parallel()

	router := newAPIRouter(t, func(options *transport.Options) { options.Health = panickingReporter{} })

	recorder := doCall(router, nethttp.MethodGet, "/health", "", "")
	if recorder.Code != nethttp.StatusInternalServerError {
		t.Fatalf("код = %d", recorder.Code)
	}
	if code := decodeProblem(t, recorder).Code; code != "INTERNAL_ERROR" {
		t.Errorf("код причины = %q", code)
	}
}

func TestRequestTimeout(t *testing.T) {
	t.Parallel()

	router := newAPIRouter(t, func(options *transport.Options) {
		options.RequestTimeout = 20 * time.Millisecond
		options.Notifications = &fakeJournal{block: true}
	})

	recorder := doCall(router, nethttp.MethodGet, "/api/v1/notifications", "", testToken)
	if recorder.Code != nethttp.StatusServiceUnavailable {
		t.Fatalf("код = %d, тело: %s", recorder.Code, recorder.Body.String())
	}
	if code := decodeProblem(t, recorder).Code; code != "SERVICE_UNAVAILABLE" {
		t.Errorf("код причины = %q", code)
	}
}

func TestBodyLimit(t *testing.T) {
	t.Parallel()

	router := newAPIRouter(t, func(options *transport.Options) { options.BodyLimitBytes = 32 })

	body := `{"user_id":55,"token":"` + strings.Repeat("a", 100) + `","platform":"android"}`
	recorder := doCall(router, nethttp.MethodPost, "/api/v1/device-tokens", body, testToken)
	if recorder.Code != nethttp.StatusRequestEntityTooLarge {
		t.Fatalf("код = %d, тело: %s", recorder.Code, recorder.Body.String())
	}
	if code := decodeProblem(t, recorder).Code; code != "REQUEST_TOO_LARGE" {
		t.Errorf("код причины = %q", code)
	}
}

func TestMetricsRoute(t *testing.T) {
	t.Parallel()

	registry := metrics.New(metrics.Options{SendBuckets: []float64{0.1, 1}})
	registry.ObserveSend(domain.ChannelEmail, domain.NotificationStatusSent, 50*time.Millisecond)

	router := newAPIRouter(t, func(options *transport.Options) { options.Metrics = registry })

	anonymous := doCall(router, nethttp.MethodGet, "/metrics", "", "")
	if anonymous.Code != nethttp.StatusUnauthorized {
		t.Fatalf("код без токена = %d", anonymous.Code)
	}
	if contentType := anonymous.Header().Get("Content-Type"); contentType != transport.ProblemContentType {
		t.Errorf("тип содержимого = %q", contentType)
	}

	authorized := doCall(router, nethttp.MethodGet, "/metrics", "", testToken)
	if authorized.Code != nethttp.StatusOK {
		t.Fatalf("код с токеном = %d", authorized.Code)
	}

	body := authorized.Body.String()
	for _, fragment := range []string{
		"# TYPE notifications_sent_total counter",
		`notifications_sent_total{channel="email"} 1`,
	} {
		if !strings.Contains(body, fragment) {
			t.Errorf("в выводе нет %q:\n%s", fragment, body)
		}
	}

	disabled := newAPIRouter(t, func(options *transport.Options) { options.MetricsEnabled = false })
	absent := doCall(disabled, nethttp.MethodGet, "/metrics", "", testToken)
	if absent.Code != nethttp.StatusNotFound {
		t.Fatalf("код отключённых метрик = %d", absent.Code)
	}
	if code := decodeProblem(t, absent).Code; code != "NOT_FOUND" {
		t.Errorf("код причины = %q", code)
	}
}

func TestMetricsRequestDoesNotTouchDatabase(t *testing.T) {
	t.Parallel()

	queries := &countingQuerier{}
	router := newAPIRouter(t, func(options *transport.Options) {
		options.Queries = queries
		options.Notifications = &queryingJournal{queries: queries}
	})

	// Журнал действительно обращается к базе — счётчик должен расти.
	doCall(router, nethttp.MethodGet, "/api/v1/notifications", "", testToken)
	if queries.calls == 0 {
		t.Fatal("журнал не обратился к базе: проверка бессмысленна")
	}

	queries.calls = 0

	for i := 0; i < 3; i++ {
		recorder := doCall(router, nethttp.MethodGet, "/metrics", "", testToken)
		if recorder.Code != nethttp.StatusOK {
			t.Fatalf("код метрик = %d", recorder.Code)
		}
	}
	if queries.calls != 0 {
		t.Fatalf("запрос метрик обратился к базе %d раз", queries.calls)
	}
}

func TestReadinessSeparateFromLiveness(t *testing.T) {
	t.Parallel()

	// Живость в норме, готовность нарушена: трафик направлять нельзя.
	router := newAPIRouter(t, func(options *transport.Options) {
		options.Ready = fakeReporter{report: degradedReport()}
	})

	live := doCall(router, nethttp.MethodGet, "/health", "", "")
	if live.Code != nethttp.StatusOK {
		t.Fatalf("код живости = %d", live.Code)
	}

	notReady := doCall(router, nethttp.MethodGet, "/ready", "", "")
	if notReady.Code != nethttp.StatusServiceUnavailable {
		t.Fatalf("код готовности = %d", notReady.Code)
	}
	if strings.Contains(notReady.Body.String(), "database") {
		t.Errorf("готовность раскрывает зависимости: %s", notReady.Body.String())
	}

	// Живость нарушена, готовность в норме: сервис отвечает, но деградирован.
	router = newAPIRouter(t, func(options *transport.Options) {
		options.Health = fakeReporter{report: degradedReport()}
		options.Ready = fakeReporter{report: healthyReport()}
	})

	degraded := doCall(router, nethttp.MethodGet, "/health", "", "")
	if degraded.Code != nethttp.StatusServiceUnavailable {
		t.Fatalf("код живости при сбое = %d", degraded.Code)
	}
	body := strings.ToLower(degraded.Body.String())
	for _, forbidden := range []string{"@", "password", "dsn", "amqp://", "token"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("ответ живости раскрывает %q: %s", forbidden, degraded.Body.String())
		}
	}

	ready := doCall(router, nethttp.MethodGet, "/ready", "", "")
	if ready.Code != nethttp.StatusOK {
		t.Fatalf("код готовности = %d", ready.Code)
	}
}

func TestDocsOnlyInDevelopment(t *testing.T) {
	t.Parallel()

	production := newAPIRouter(t, nil)
	hidden := doCall(production, nethttp.MethodGet, "/docs", "", "")
	if hidden.Code != nethttp.StatusNotFound {
		t.Fatalf("код без режима разработки = %d", hidden.Code)
	}

	development := newAPIRouter(t, func(options *transport.Options) { options.DevMode = true })
	shown := doCall(development, nethttp.MethodGet, "/docs", "", "")
	if shown.Code != nethttp.StatusOK {
		t.Fatalf("код документации = %d", shown.Code)
	}
	if !strings.Contains(shown.Body.String(), "swagger-ui") {
		t.Errorf("страница документации не отдана")
	}

	spec := doCall(development, nethttp.MethodGet, "/docs/openapi.yaml", "", "")
	if spec.Code != nethttp.StatusOK || !strings.Contains(spec.Body.String(), "openapi:") {
		t.Fatalf("код спецификации = %d", spec.Code)
	}
}

func TestAccessLogHasNoSensitiveData(t *testing.T) {
	t.Parallel()

	var buffer bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelDebug}))

	router := newAPIRouter(t, func(options *transport.Options) { options.Logger = logger })

	request := httptest.NewRequestWithContext(context.Background(),
		nethttp.MethodGet, "/api/v1/notifications?email=user@example.com", nil)
	request.Header.Set("Authorization", "Bearer "+testToken)
	request.Header.Set(transport.HeaderRequestID, "req-trace-0001")

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("код = %d", recorder.Code)
	}
	if buffer.Len() == 0 {
		t.Fatal("журнал обращений пуст")
	}

	entry := buffer.String()
	for _, forbidden := range []string{"user@example.com", "email=", testToken, "Authorization"} {
		if strings.Contains(entry, forbidden) {
			t.Errorf("в журнале обращений найдено %q: %s", forbidden, entry)
		}
	}
	for _, required := range []string{
		`"route"`,
		`"method"`,
		`"status"`,
		`"duration_ms"`,
		`"correlation_id":"req-trace-0001"`,
	} {
		if !strings.Contains(entry, required) {
			t.Errorf("в журнале обращений нет поля %s: %s", required, entry)
		}
	}
}

// countingQuerier считает обращения к базе: запрос метрик к ней не ходит.
type countingQuerier struct {
	calls int
}

func (q *countingQuerier) Exec(context.Context, string, ...any) (ports.Result, error) {
	q.calls++
	return nil, errQuerierUnused
}

func (q *countingQuerier) Query(context.Context, string, ...any) (ports.Rows, error) {
	q.calls++
	return nil, errQuerierUnused
}

func (q *countingQuerier) QueryRow(context.Context, string, ...any) ports.Row {
	q.calls++
	return countingRow{}
}

// queryingJournal обращается к базе так же, как настоящий репозиторий.
type queryingJournal struct {
	queries *countingQuerier
}

func (j *queryingJournal) ListPage(
	ctx context.Context,
	q ports.Querier,
	_ ports.NotificationPageFilter,
) ([]domain.Notification, error) {
	if _, err := q.Query(ctx, "select 1"); err != nil {
		return nil, err
	}

	return nil, nil
}

// countingRow не отдаёт данных: журнал в этой проверке пуст.
type countingRow struct{}

func (countingRow) Scan(...any) error { return errQuerierUnused }

// errQuerierUnused — подставная база без данных.
var errQuerierUnused = errors.New("подставная база не используется")
