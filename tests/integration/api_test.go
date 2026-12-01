package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/sergey126992/courier-notifier/internal/app/channels"
	"github.com/sergey126992/courier-notifier/internal/app/dlq"
	"github.com/sergey126992/courier-notifier/internal/app/preferences"
	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/clock"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/observability/health"
	"github.com/sergey126992/courier-notifier/internal/ports"
	transport "github.com/sergey126992/courier-notifier/internal/transport/http"
)

// apiToken — сервисный токен служебных маршрутов в проверках.
const apiToken = "integration-service-token"

// apiRouter собирает служебный сервер на реальной базе.
func apiRouter(t *testing.T) *gin.Engine {
	t.Helper()

	pool := requirePool(t)
	backoff, err := domain.NewBackoff([]time.Duration{time.Second}, 3, 0, nil)
	if err != nil {
		t.Fatalf("расписание повторов: %v", err)
	}

	scenario := sending.NewScenario(sending.Options{
		Queries:       pool,
		Transactions:  pool,
		Notifications: postgres.NewNotificationRepository(pool),
		Attempts:      postgres.NewAttemptRepository(),
		Backoff:       backoff,
		Clock:         clock.New(),
	})

	return transport.NewRouter(transport.Options{
		Health:         fakeReportReporter{},
		Mode:           gin.TestMode,
		APIToken:       apiToken,
		PageLimit:      50,
		MaxPageLimit:   100,
		RequestTimeout: 10 * time.Second,
		BodyLimitBytes: 4096,
		Queries:        pool,
		Notifications:  postgres.NewNotificationRepository(pool),
		PushMessages:   postgres.NewPushRepository(),
		Dlq:            postgres.NewDlqRepository(),
		Retrier:        scenario,
		DlqReplayer: dlq.NewService(dlq.Options{
			Transactions:  pool,
			Entries:       postgres.NewDlqRepository(),
			Notifications: postgres.NewNotificationRepository(pool),
			Backoff:       backoff,
			Clock:         clock.New(),
		}),
		Preferences: &preferences.Service{
			Transactions:  pool,
			Queries:       pool,
			Preferences:   postgres.NewPreferenceRepository("Europe/Moscow"),
			Policy:        domain.DefaultPolicy(),
			Rules:         preferenceRules(t),
			Enabled:       preferenceEnabled(),
			DefaultLocale: domain.LocaleRU,
		},
		Links: channels.NewLinkService(channels.LinkOptions{
			Transactions: pool,
			Queries:      pool,
			Tokens:       postgres.NewTelegramLinkRepository(),
			Bindings:     postgres.NewChannelBindingRepository(),
			Clock:        clock.New(),
			Enabled:      true,
			BotUsername:  "notifier_bot",
			TokenTTL:     time.Hour,
		}),
		Devices: channels.NewDeviceService(channels.DeviceOptions{
			Transactions: pool,
			Tokens:       postgres.NewDeviceTokenRepository(),
			Clock:        clock.New(),
		}),
	})
}

// fakeReportReporter сообщает, что зависимости в норме.
type fakeReportReporter struct{}

func (fakeReportReporter) Report(context.Context) health.Report {
	return health.Report{Status: health.StatusOK, GeneratedAt: time.Now().UTC()}
}

// apiCall выполняет запрос к служебному серверу с сервисным токеном.
func apiCall(t *testing.T, router *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()

	request := httptest.NewRequestWithContext(testContext(t), method, path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+apiToken)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	return recorder
}

// apiPage разбирает страницу журнала.
type apiPage struct {
	Data []struct {
		ID       int64  `json:"id"`
		Channel  string `json:"channel"`
		Status   string `json:"status"`
		OrderID  *int64 `json:"order_id"`
		EventID  string `json:"event_id"`
		Template string `json:"template"`
	} `json:"data"`
	NextCursor *string `json:"next_cursor"`
}

// decodePage разбирает страницу журнала из ответа.
func decodePage(t *testing.T, recorder *httptest.ResponseRecorder) apiPage {
	t.Helper()

	var page apiPage
	if err := json.Unmarshal(recorder.Body.Bytes(), &page); err != nil {
		t.Fatalf("тело страницы не разобрано: %v", err)
	}

	return page
}

// apiError разбирает ошибку единого формата.
func apiError(t *testing.T, recorder *httptest.ResponseRecorder) transport.Problem {
	t.Helper()

	var problem transport.Problem
	if err := json.Unmarshal(recorder.Body.Bytes(), &problem); err != nil {
		t.Fatalf("тело ошибки не разобрано: %v", err)
	}

	return problem
}

// notificationInStatus создаёт строку журнала в заданном состоянии.
func notificationInStatus(t *testing.T, pool *postgres.Pool, status domain.NotificationStatus) domain.Notification {
	t.Helper()

	ctx := testContext(t)
	repository := postgres.NewNotificationRepository(pool)
	created := insertNotification(t, pool, newUUID(t), domain.RecipientID(nextOrderID()), domain.ChannelEmail,
		domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	queued := mustTake(t, created)
	saved, err := repository.Save(ctx, pool, queued, domain.NotificationStatusCreated)
	if err != nil {
		t.Fatalf("переход в очередь: %v", err)
	}

	switch status {
	case domain.NotificationStatusQueued:
		return saved
	case domain.NotificationStatusSent:
		sent, markErr := saved.MarkSent(time.Now().UTC())
		if markErr != nil {
			t.Fatalf("MarkSent: %v", markErr)
		}
		result, saveErr := repository.Save(ctx, pool, sent, domain.NotificationStatusQueued)
		if saveErr != nil {
			t.Fatalf("сохранение отправленного: %v", saveErr)
		}
		return result
	case domain.NotificationStatusFailed:
		failed, failErr := saved.Fail(domain.ErrorCodeTemplateNotFound)
		if failErr != nil {
			t.Fatalf("Fail: %v", failErr)
		}
		result, saveErr := repository.Save(ctx, pool, failed, domain.NotificationStatusQueued)
		if saveErr != nil {
			t.Fatalf("сохранение отказа: %v", saveErr)
		}
		return result
	default:
		t.Fatalf("неизвестное состояние %q", status)
		return domain.Notification{}
	}
}

func TestAPIJournalFilters(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	router := apiRouter(t)

	emailID := insertNotification(t, pool, newUUID(t), domain.RecipientID(101), domain.ChannelEmail,
		domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail).ID
	pushID := insertNotification(t, pool, newUUID(t), domain.RecipientID(102), domain.ChannelPush,
		domain.EventTypeOrderDelivered, domain.TemplateOrderDeliveredPush).ID

	all := apiCall(t, router, nethttp.MethodGet, "/api/v1/notifications", "")
	if all.Code != nethttp.StatusOK {
		t.Fatalf("код = %d, тело: %s", all.Code, all.Body.String())
	}
	if page := decodePage(t, all); len(page.Data) != 2 {
		t.Fatalf("строк без фильтров = %d", len(page.Data))
	}

	byChannel := apiCall(t, router, nethttp.MethodGet, "/api/v1/notifications?channel=push", "")
	if page := decodePage(t, byChannel); len(page.Data) != 1 || page.Data[0].ID != pushID.Int64() {
		t.Fatalf("фильтр по каналу: %+v", page.Data)
	}

	byRecipient := apiCall(t, router, nethttp.MethodGet, "/api/v1/notifications?recipient_id=101", "")
	if page := decodePage(t, byRecipient); len(page.Data) != 1 || page.Data[0].ID != emailID.Int64() {
		t.Fatalf("фильтр по получателю: %+v", page.Data)
	}

	byStatus := apiCall(t, router, nethttp.MethodGet, "/api/v1/notifications?status=sent", "")
	if page := decodePage(t, byStatus); len(page.Data) != 0 {
		t.Fatalf("фильтр по статусу: %+v", page.Data)
	}

	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	byPeriod := apiCall(t, router, nethttp.MethodGet, "/api/v1/notifications?from="+future, "")
	if page := decodePage(t, byPeriod); len(page.Data) != 0 {
		t.Fatalf("фильтр по периоду: %+v", page.Data)
	}
}

func TestAPIJournalKeysetStable(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	router := apiRouter(t)

	for i := 0; i < 5; i++ {
		insertNotification(t, pool, newUUID(t), domain.RecipientID(200+i), domain.ChannelEmail,
			domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)
	}

	first := apiCall(t, router, nethttp.MethodGet, "/api/v1/notifications?limit=2", "")
	if first.Code != nethttp.StatusOK {
		t.Fatalf("код = %d", first.Code)
	}
	page := decodePage(t, first)
	if len(page.Data) != 2 || page.NextCursor == nil {
		t.Fatalf("первая страница: %+v", page)
	}
	seen := map[int64]bool{}
	for _, row := range page.Data {
		seen[row.ID] = true
	}

	// Новые строки во время чтения не должны сдвигать страницы.
	for i := 0; i < 3; i++ {
		insertNotification(t, pool, newUUID(t), domain.RecipientID(300+i), domain.ChannelEmail,
			domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)
	}

	cursor := *page.NextCursor
	second := apiCall(t, router, nethttp.MethodGet, "/api/v1/notifications?limit=2&cursor="+cursor, "")
	if second.Code != nethttp.StatusOK {
		t.Fatalf("код второй страницы = %d, тело: %s", second.Code, second.Body.String())
	}
	next := decodePage(t, second)
	for _, row := range next.Data {
		if seen[row.ID] {
			t.Fatalf("строка %d повторилась на второй странице", row.ID)
		}
		if row.ID >= page.Data[len(page.Data)-1].ID {
			t.Fatalf("строка %d не старше курсора %d", row.ID, page.Data[len(page.Data)-1].ID)
		}
	}

	broken := apiCall(t, router, nethttp.MethodGet, "/api/v1/notifications?cursor=broken", "")
	if broken.Code != nethttp.StatusBadRequest {
		t.Fatalf("код испорченного курсора = %d", broken.Code)
	}
	if code := apiError(t, broken).Code; code != "INVALID_CURSOR" {
		t.Errorf("код причины = %q", code)
	}
}

func TestAPIJournalHasNoPersonalData(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	router := apiRouter(t)

	userID := nextOrderID()
	insertContact(t, postgres.NewContactRepository(), userID, fmt.Sprintf("user%d@example.com", userID))
	insertNotification(t, pool, newUUID(t), domain.RecipientID(userID), domain.ChannelEmail,
		domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	recorder := apiCall(t, router, nethttp.MethodGet, "/api/v1/notifications", "")
	body := strings.ToLower(recorder.Body.String())

	for _, forbidden := range []string{"@example.com", "example.com", "phone", "chat_id", "device_token"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("в ответе журнала найдено %q: %s", forbidden, recorder.Body.String())
		}
	}
}

func TestAPIRetryStatuses(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	router := apiRouter(t)

	failed := notificationInStatus(t, pool, domain.NotificationStatusFailed)
	sent := notificationInStatus(t, pool, domain.NotificationStatusSent)

	retried := apiCall(t, router, nethttp.MethodPost, fmt.Sprintf("/api/v1/notifications/%d/retry", failed.ID.Int64()), "")
	if retried.Code != nethttp.StatusOK {
		t.Fatalf("код повтора = %d, тело: %s", retried.Code, retried.Body.String())
	}

	var repeated struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(retried.Body.Bytes(), &repeated); err != nil {
		t.Fatalf("тело повтора не разобрано: %v", err)
	}
	if repeated.Status != "error" {
		t.Errorf("состояние после повтора = %q", repeated.Status)
	}

	alreadySent := apiCall(t, router, nethttp.MethodPost, fmt.Sprintf("/api/v1/notifications/%d/retry", sent.ID.Int64()), "")
	if alreadySent.Code != nethttp.StatusConflict {
		t.Fatalf("код повтора отправленного = %d", alreadySent.Code)
	}
	if code := apiError(t, alreadySent).Code; code != "NOTIFICATION_ALREADY_SENT" {
		t.Errorf("код причины = %q", code)
	}

	missing := apiCall(t, router, nethttp.MethodPost, "/api/v1/notifications/9999999/retry", "")
	if missing.Code != nethttp.StatusNotFound {
		t.Fatalf("код отсутствующей строки = %d", missing.Code)
	}
}

func TestAPIDlqListAndReplay(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	router := apiRouter(t)

	failed := notificationInStatus(t, pool, domain.NotificationStatusFailed)
	errorCode := domain.ErrorCodeTemplateNotFound.String()
	entries := postgres.NewDlqRepository()
	opened, err := entries.UpsertOpen(testContext(t), pool, ports.DlqRecord{
		NotificationID: failed.ID,
		Channel:        failed.Channel,
		State:          domain.DlqStateOpen,
		EventID:        failed.EventID,
		EventType:      failed.EventType,
		RecipientID:    failed.RecipientID,
		RecipientRole:  failed.Role,
		ErrorCode:      &errorCode,
		Attempts:       1,
		FailedAt:       time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("запись отказов: %v", err)
	}

	listed := apiCall(t, router, nethttp.MethodGet, "/api/v1/dlq?state=open&channel=email", "")
	if listed.Code != nethttp.StatusOK {
		t.Fatalf("код перечня = %d, тело: %s", listed.Code, listed.Body.String())
	}
	if !strings.Contains(listed.Body.String(), fmt.Sprintf("\"id\":%d", opened.ID)) {
		t.Errorf("запись не найдена в перечне: %s", listed.Body.String())
	}

	replayed := apiCall(t, router, nethttp.MethodPost, fmt.Sprintf("/api/v1/dlq/%d/replay", opened.ID), "")
	if replayed.Code != nethttp.StatusOK {
		t.Fatalf("код повтора записи = %d, тело: %s", replayed.Code, replayed.Body.String())
	}

	if err := entries.Resolve(testContext(t), pool, failed.ID, failed.Channel, time.Now().UTC()); err != nil {
		t.Fatalf("закрытие записи отказов: %v", err)
	}

	again := apiCall(t, router, nethttp.MethodPost, fmt.Sprintf("/api/v1/dlq/%d/replay", opened.ID), "")
	if again.Code != nethttp.StatusConflict {
		t.Fatalf("код повторного повтора = %d", again.Code)
	}
	if code := apiError(t, again).Code; code != "DLQ_ENTRY_ALREADY_RESOLVED" {
		t.Errorf("код причины = %q", code)
	}

	missing := apiCall(t, router, nethttp.MethodPost, "/api/v1/dlq/9999999/replay", "")
	if missing.Code != nethttp.StatusNotFound {
		t.Fatalf("код отсутствующей записи = %d", missing.Code)
	}
	if code := apiError(t, missing).Code; code != "DLQ_ENTRY_NOT_FOUND" {
		t.Errorf("код причины = %q", code)
	}

	// Повтор вернул ту же строку журнала, второй строки нет.
	if count := countRows(t, pool, `SELECT count(*) FROM notifications`); count != 1 {
		t.Errorf("строк журнала = %d", count)
	}
}

func TestAPIPreferencesSetAndReset(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	router := apiRouter(t)

	userID := nextOrderID()
	body := fmt.Sprintf(`{"user_id":%d,"role":"sender","preferences":[
		{"event_type":"order.created","channels":["email"],"locale":"ru"},
		{"event_type":"order.delivered","channels":["push","email"]}]}`, userID)

	saved := apiCall(t, router, nethttp.MethodPatch, "/api/v1/preferences", body)
	if saved.Code != nethttp.StatusOK {
		t.Fatalf("код сохранения = %d, тело: %s", saved.Code, saved.Body.String())
	}
	if count := countRows(t, pool, `SELECT count(*) FROM notification_preferences WHERE user_id = $1`, userID); count != 2 {
		t.Fatalf("сохранённых строк = %d", count)
	}

	read := apiCall(t, router, nethttp.MethodGet, fmt.Sprintf("/api/v1/preferences?user_id=%d", userID), "")
	if read.Code != nethttp.StatusOK {
		t.Fatalf("код чтения = %d, тело: %s", read.Code, read.Body.String())
	}
	if !strings.Contains(read.Body.String(), `"source":"user"`) {
		t.Errorf("источник настроек не указан: %s", read.Body.String())
	}

	invalid := fmt.Sprintf(`{"user_id":%d,"preferences":[{"event_type":"order.created","channels":["carrier"]}]}`, userID)
	rejected := apiCall(t, router, nethttp.MethodPatch, "/api/v1/preferences", invalid)
	if rejected.Code != nethttp.StatusUnprocessableEntity {
		t.Fatalf("код неверного набора = %d, тело: %s", rejected.Code, rejected.Body.String())
	}
	problem := apiError(t, rejected)
	if len(problem.Errors) == 0 || problem.Errors[0].Code != "PREFERENCE_INVALID_CHANNEL" {
		t.Errorf("нарушения = %+v", problem.Errors)
	}

	// Сброс одной строки: удаляется только выбранный тип события, действует матрица.
	reset := fmt.Sprintf(`{"user_id":%d,"preferences":[{"event_type":"order.created","reset":true}]}`, userID)
	cleared := apiCall(t, router, nethttp.MethodPatch, "/api/v1/preferences", reset)
	if cleared.Code != nethttp.StatusOK {
		t.Fatalf("код сброса = %d, тело: %s", cleared.Code, cleared.Body.String())
	}
	if count := countRows(t, pool, `SELECT count(*) FROM notification_preferences WHERE user_id = $1`, userID); count != 1 {
		t.Errorf("после сброса строк = %d", count)
	}
}

func TestAPIDeviceTokens(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	router := apiRouter(t)

	userID := nextOrderID()
	token := fmt.Sprintf("device-token-%d-abcdefgh", userID)
	body := fmt.Sprintf(`{"user_id":%d,"token":%q,"platform":"android","locale":"ru","app_version":"1.0.0"}`, userID, token)

	created := apiCall(t, router, nethttp.MethodPost, "/api/v1/device-tokens", body)
	if created.Code != nethttp.StatusCreated {
		t.Fatalf("код регистрации = %d, тело: %s", created.Code, created.Body.String())
	}
	if strings.Contains(created.Body.String(), token) {
		t.Errorf("ответ раскрывает токен: %s", created.Body.String())
	}

	var registered struct {
		Data struct {
			ID          int64  `json:"id"`
			Fingerprint string `json:"fingerprint"`
		} `json:"data"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &registered); err != nil {
		t.Fatalf("тело регистрации не разобрано: %v", err)
	}
	if registered.Data.ID == 0 || registered.Data.Fingerprint == "" {
		t.Fatalf("ответ регистрации: %+v", registered.Data)
	}

	revoked := apiCall(t, router, nethttp.MethodDelete, fmt.Sprintf("/api/v1/device-tokens/%d", registered.Data.ID), "")
	if revoked.Code != nethttp.StatusNoContent {
		t.Fatalf("код отзыва = %d", revoked.Code)
	}

	repeated := apiCall(t, router, nethttp.MethodDelete, fmt.Sprintf("/api/v1/device-tokens/%d", registered.Data.ID), "")
	if repeated.Code != nethttp.StatusAccepted {
		t.Fatalf("код повторного отзыва = %d, тело: %s", repeated.Code, repeated.Body.String())
	}

	missing := apiCall(t, router, nethttp.MethodDelete, "/api/v1/device-tokens/9999999", "")
	if missing.Code != nethttp.StatusNotFound {
		t.Fatalf("код отсутствующего токена = %d", missing.Code)
	}
}

func TestAPITelegramBindings(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)
	router := apiRouter(t)

	userID := nextOrderID()
	started := apiCall(t, router, nethttp.MethodPost, "/api/v1/channel-bindings/telegram/start",
		fmt.Sprintf(`{"user_id":%d}`, userID))
	if started.Code != nethttp.StatusCreated {
		t.Fatalf("код выпуска ссылки = %d, тело: %s", started.Code, started.Body.String())
	}
	if !strings.Contains(started.Body.String(), "https://t.me/notifier_bot") {
		t.Errorf("ссылка не выпущена: %s", started.Body.String())
	}

	bindings := apiCall(t, router, nethttp.MethodGet,
		fmt.Sprintf("/api/v1/channel-bindings?user_id=%d", userID), "")
	if bindings.Code != nethttp.StatusOK {
		t.Fatalf("код перечня = %d", bindings.Code)
	}
	if !strings.Contains(bindings.Body.String(), `"status":"pending"`) {
		t.Errorf("ожидание привязки не показано: %s", bindings.Body.String())
	}
}
