package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	nethttp "net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/sergey126992/courier-notifier/internal/app/channels"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// chatIDPattern проверяет идентификатор чата Telegram: числовой, у групп отрицательный.
var chatIDPattern = regexp.MustCompile(`^-?\d{1,20}$`)

// listNotifications отдаёт страницу журнала уведомлений.
func (a *api) listNotifications(c *gin.Context) {
	ctx := c.Request.Context()

	limit, ok := a.pageLimitValue(c)
	if !ok {
		return
	}

	filter := ports.NotificationPageFilter{Limit: limit}

	if raw := strings.TrimSpace(c.Query("status")); raw != "" {
		status, err := domain.ParseNotificationStatus(raw)
		if err != nil {
			a.respondProblem(c, codeValidationFailed, fieldError("status", string(codeValidationFailed)))
			return
		}
		filter.Status = &status
	}
	if raw := strings.TrimSpace(c.Query("channel")); raw != "" {
		channel, err := domain.ParseChannel(raw)
		if err != nil {
			a.respondProblem(c, codeValidationFailed, fieldError("channel", string(codeValidationFailed)))
			return
		}
		filter.Channel = &channel
	}
	orderID, found := a.queryID(c, "order_id")
	if !found {
		return
	}
	filter.OrderID = orderID

	recipientID, found := a.queryRecipient(c, "recipient_id")
	if !found {
		return
	}
	filter.RecipientID = recipientID

	var from, to *time.Time
	if from, ok = a.queryMoment(c, "from"); !ok {
		return
	}
	if to, ok = a.queryMoment(c, "to"); !ok {
		return
	}
	filter.From, filter.To = from, to

	before, ok := a.cursorValue(c)
	if !ok {
		return
	}
	filter.BeforeID = before

	rows, err := a.notifications.ListPage(ctx, a.queries, filter)
	if err != nil {
		a.failed(c, err)
		return
	}

	data := make([]notificationDTO, 0, len(rows))
	for _, notification := range rows {
		data = append(data, newNotificationDTO(notification))
	}

	a.writePage(c, data, rows, limit)
}

// retryNotification повторяет строку журнала без создания второго уведомления.
func (a *api) retryNotification(c *gin.Context) {
	id, ok := a.idParam(c)
	if !ok {
		return
	}

	notification, err := a.retrier.RetryManually(c.Request.Context(), domain.NotificationID(id))
	if err != nil {
		a.failed(c, err)
		return
	}

	writeJSON(c, nethttp.StatusOK, newNotificationDTO(notification))
}

// listPushMessages отдаёт страницу журнала push.
func (a *api) listPushMessages(c *gin.Context) {
	limit, ok := a.pageLimitValue(c)
	if !ok {
		return
	}

	before, ok := a.cursorValue(c)
	if !ok {
		return
	}

	rows, err := a.pushMessages.List(c.Request.Context(), a.queries, before, limit)
	if err != nil {
		a.failed(c, err)
		return
	}

	data := make([]pushMessageDTO, 0, len(rows))
	for _, message := range rows {
		data = append(data, newPushMessageDTO(message))
	}

	a.writePushPage(c, data, rows, limit)
}

// listDlq отдаёт страницу очереди отказов.
func (a *api) listDlq(c *gin.Context) {
	limit, ok := a.pageLimitValue(c)
	if !ok {
		return
	}

	filter := ports.DlqPageFilter{Limit: limit}

	if raw := strings.TrimSpace(c.Query("channel")); raw != "" {
		channel, err := domain.ParseChannel(raw)
		if err != nil {
			a.respondProblem(c, codeValidationFailed, fieldError("channel", string(codeValidationFailed)))
			return
		}
		filter.Channel = &channel
	}
	if raw := strings.TrimSpace(c.Query("state")); raw != "" {
		state, err := domain.ParseDlqState(raw)
		if err != nil {
			a.respondProblem(c, codeValidationFailed, fieldError("state", string(codeValidationFailed)))
			return
		}
		filter.State = &state
	}

	from, ok := a.queryMoment(c, "from")
	if !ok {
		return
	}
	to, ok := a.queryMoment(c, "to")
	if !ok {
		return
	}
	filter.From, filter.To = from, to

	before, ok := a.cursorValue(c)
	if !ok {
		return
	}
	filter.BeforeID = before

	rows, err := a.dlq.ListPage(c.Request.Context(), a.queries, filter)
	if err != nil {
		a.failed(c, err)
		return
	}

	data := make([]dlqEntryDTO, 0, len(rows))
	for _, entry := range rows {
		data = append(data, newDlqEntryDTO(entry))
	}

	var next *string
	if len(rows) == limit {
		cursor := encodeCursor(rows[len(rows)-1].ID)
		next = &cursor
	}

	writeJSON(c, nethttp.StatusOK, pageResponse[dlqEntryDTO]{Data: data, NextCursor: next})
}

// replayDlq повторяет запись очереди отказов.
func (a *api) replayDlq(c *gin.Context) {
	id, ok := a.idParam(c)
	if !ok {
		return
	}

	entry, err := a.dlqReplayer.Replay(c.Request.Context(), id)
	if err != nil {
		a.failed(c, err)
		return
	}

	writeJSON(c, nethttp.StatusOK, newDlqReplayDTO(entry))
}

// deviceTokenRequest — тело регистрации токена устройства.
type deviceTokenRequest struct {
	UserID     int64  `json:"user_id"`
	Token      string `json:"token"`
	Platform   string `json:"platform"`
	Locale     string `json:"locale"`
	AppVersion string `json:"app_version"`
}

// registerDeviceToken регистрирует или обновляет токен устройства.
func (a *api) registerDeviceToken(c *gin.Context) {
	var request deviceTokenRequest
	if !a.decodeJSON(c, &request) {
		return
	}

	fields := make([]ProblemField, 0, 3)
	if request.UserID <= 0 {
		fields = append(fields, fieldError("user_id", string(codeDeviceTokenInvalid)))
	}
	if strings.TrimSpace(request.Token) == "" {
		fields = append(fields, fieldError("token", string(codeDeviceTokenInvalid)))
	}
	if !domain.ValidDevicePlatform(request.Platform) {
		fields = append(fields, fieldError("platform", string(codeDeviceTokenInvalid)))
	}
	if len(fields) > 0 {
		a.respondProblem(c, codeDeviceTokenInvalid, fields...)
		return
	}

	view, created, err := a.devices.Register(c.Request.Context(), channels.DeviceInput{
		UserID:     domain.RecipientID(request.UserID),
		Token:      request.Token,
		Platform:   request.Platform,
		Locale:     request.Locale,
		AppVersion: request.AppVersion,
	})
	if err != nil {
		a.failed(c, err)
		return
	}

	status := nethttp.StatusOK
	if created {
		status = nethttp.StatusCreated
	}

	writeJSON(c, status, newDeviceTokenData(view))
}

// revokeDeviceToken отзывает токен устройства по идентификатору.
func (a *api) revokeDeviceToken(c *gin.Context) {
	id, ok := a.idParam(c)
	if !ok {
		return
	}

	_, already, err := a.devices.RevokeByID(c.Request.Context(), id)
	if err != nil {
		a.failed(c, err)
		return
	}

	if already {
		c.Status(nethttp.StatusAccepted)
		return
	}

	c.Status(nethttp.StatusNoContent)
}

// showPreferences отдаёт действующие настройки получателя.
func (a *api) showPreferences(c *gin.Context) {
	userID, ok := a.queryUserID(c)
	if !ok {
		return
	}

	role, ok := a.roleFromQuery(c)
	if !ok {
		return
	}

	items, err := a.preferences.Effective(c.Request.Context(), domain.RecipientID(userID), role)
	if err != nil {
		a.failed(c, err)
		return
	}

	writeJSON(c, nethttp.StatusOK, newPreferencesResponse(domain.RecipientID(userID), items))
}

// preferenceRowRequest — строка набора настроек из запроса.
type preferenceRowRequest struct {
	EventType  string   `json:"event_type"`
	Channels   []string `json:"channels"`
	QuietHours *struct {
		From     string `json:"from"`
		To       string `json:"to"`
		Timezone string `json:"timezone"`
	} `json:"quiet_hours"`
	Locale string `json:"locale"`
	Reset  bool   `json:"reset"`
}

// preferencesRequest — тело сохранения набора настроек.
type preferencesRequest struct {
	UserID      int64                  `json:"user_id"`
	Role        string                 `json:"role"`
	Preferences []preferenceRowRequest `json:"preferences"`
}

// updatePreferences проверяет и сохраняет набор настроек целиком.
func (a *api) updatePreferences(c *gin.Context) {
	var request preferencesRequest
	if !a.decodeJSON(c, &request) {
		return
	}

	if request.UserID <= 0 {
		a.respondProblem(c, codeValidationFailed, fieldError("user_id", string(codeValidationFailed)))
		return
	}
	if request.Preferences == nil {
		a.respondProblem(c, codeValidationFailed, fieldError("preferences", string(codeValidationFailed)))
		return
	}

	role, ok := a.roleFromValue(c, request.Role)
	if !ok {
		return
	}

	rows := make([]domain.PreferenceRequest, 0, len(request.Preferences))
	for _, row := range request.Preferences {
		channels := make([]domain.Channel, 0, len(row.Channels))
		for _, channel := range row.Channels {
			channels = append(channels, domain.Channel(channel))
		}

		domainRow := domain.PreferenceRequest{
			EventType: domain.EventType(row.EventType),
			Channels:  channels,
			Locale:    row.Locale,
			Reset:     row.Reset,
		}
		if row.QuietHours != nil {
			domainRow.QuietHours = &domain.PreferenceValues{
				From:     row.QuietHours.From,
				To:       row.QuietHours.To,
				Timezone: row.QuietHours.Timezone,
			}
		}

		rows = append(rows, domainRow)
	}

	items, err := a.preferences.Save(c.Request.Context(), domain.RecipientID(request.UserID), rows, role)
	if err != nil {
		a.failed(c, err)
		return
	}

	writeJSON(c, nethttp.StatusOK, newPreferencesResponse(domain.RecipientID(request.UserID), items))
}

// telegramStartRequest — тело выпуска ссылки привязки.
type telegramStartRequest struct {
	UserID int64 `json:"user_id"`
}

// startTelegram выпускает одноразовую ссылку привязки.
func (a *api) startTelegram(c *gin.Context) {
	var request telegramStartRequest
	if !a.decodeJSON(c, &request) {
		return
	}

	if request.UserID <= 0 {
		a.respondProblem(c, codeValidationFailed, fieldError("user_id", string(codeValidationFailed)))
		return
	}

	start, err := a.links.Start(c.Request.Context(), domain.RecipientID(request.UserID))
	if err != nil {
		a.failed(c, err)
		return
	}

	writeJSON(c, nethttp.StatusCreated, telegramStartResponse{
		DeepLink:  start.DeepLink,
		ExpiresAt: start.ExpiresAt.UTC().Format(time.RFC3339),
		Status:    "pending",
	})
}

// telegramConfirmRequest — тело подтверждения привязки.
type telegramConfirmRequest struct {
	Token  string `json:"token"`
	ChatID string `json:"chat_id"`
}

// confirmTelegram подтверждает привязку по одноразовому токену.
func (a *api) confirmTelegram(c *gin.Context) {
	var request telegramConfirmRequest
	if !a.decodeJSON(c, &request) {
		return
	}

	fields := make([]ProblemField, 0, 2)
	if strings.TrimSpace(request.Token) == "" || len(request.Token) > 128 {
		fields = append(fields, fieldError("token", string(codeValidationFailed)))
	}
	if !chatIDPattern.MatchString(strings.TrimSpace(request.ChatID)) {
		fields = append(fields, fieldError("chat_id", string(codeValidationFailed)))
	}
	if len(fields) > 0 {
		a.respondProblem(c, codeValidationFailed, fields...)
		return
	}

	binding, err := a.links.Confirm(c.Request.Context(), request.Token, request.ChatID)
	if err != nil {
		a.failed(c, err)
		return
	}

	writeJSON(c, nethttp.StatusOK, newBindingDTO(binding))
}

// telegramRevokeRequest — тело отвязки канала.
type telegramRevokeRequest struct {
	UserID int64 `json:"user_id"`
}

// revokeTelegram отвязывает канал, сохраняя историю.
func (a *api) revokeTelegram(c *gin.Context) {
	var request telegramRevokeRequest
	if !a.decodeJSON(c, &request) {
		return
	}

	if request.UserID <= 0 {
		a.respondProblem(c, codeValidationFailed, fieldError("user_id", string(codeValidationFailed)))
		return
	}

	if err := a.links.Revoke(c.Request.Context(), domain.RecipientID(request.UserID)); err != nil {
		a.failed(c, err)
		return
	}

	c.Status(nethttp.StatusNoContent)
}

// indexBindings отдаёт статусы привязок получателя без адресов.
func (a *api) indexBindings(c *gin.Context) {
	userID, ok := a.queryUserID(c)
	if !ok {
		return
	}

	ctx := c.Request.Context()
	recipientID := domain.RecipientID(userID)

	bindings, err := a.links.Bindings(ctx, recipientID)
	if err != nil {
		a.failed(c, err)
		return
	}

	items := make([]bindingDTO, 0, len(bindings)+1)
	hasTelegram := false

	for _, binding := range bindings {
		if binding.Channel == domain.ChannelTelegram {
			hasTelegram = true
		}
		items = append(items, newBindingDTO(binding))
	}

	// Ожидание подтверждения видно интерфейсу без адреса: ссылка выпущена,
	// активной привязки ещё нет.
	if !hasTelegram {
		pending, pendingErr := a.links.Pending(ctx, recipientID)
		if pendingErr != nil {
			a.failed(c, pendingErr)
			return
		}
		if pending {
			items = append(items, bindingDTO{Channel: domain.ChannelTelegram.String(), Status: "pending"})
		}
	}

	writeJSON(c, nethttp.StatusOK, bindingsResponse{Bindings: items})
}

// telegramWebhook принимает апдейт бота по секрету заголовка.
func (a *api) telegramWebhook(c *gin.Context) {
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		if isBodyTooLarge(err) {
			a.respondProblem(c, codeRequestTooLarge)
			return
		}
		a.respondProblem(c, codeValidationFailed, fieldError("body", string(codeValidationFailed)))
		return
	}

	outcome := a.webhook.Serve(c.Request.Context(), c.GetHeader(HeaderTelegramSecret), body)
	if outcome.Forbidden {
		a.respondProblem(c, codeTelegramWebhookSecret)
		return
	}

	writeJSON(c, nethttp.StatusOK, gin.H{"ok": true})
}

// metricsHandler отдаё�� показатели в текстовом формате Prometheus 0.0.4.
//
// Обработчик только сериализует готовые значения: к базе и брокеру он не
// обращается, поэтому цена запроса не зависит от объёма журнала.
func (a *api) metricsHandler(c *gin.Context) {
	if !a.metricsEnabled || a.metrics == nil {
		a.respondProblem(c, codeNotFound)
		return
	}

	a.metrics.Handler().ServeHTTP(c.Writer, c.Request)
}

// swaggerUI отдаёт интерактивную документацию только в режиме разработки.
func (a *api) swaggerUI(c *gin.Context) {
	c.Data(nethttp.StatusOK, "text/html; charset=utf-8", []byte(swaggerHTML))
}

// openapiSpec отдаёт спецификацию служебного интерфейса.
func (a *api) openapiSpec(c *gin.Context) {
	c.Data(nethttp.StatusOK, "application/yaml", openAPISpec())
}

// swaggerHTML — минимальная страница документации без тяжёлой зависимости.
const swaggerHTML = `<!DOCTYPE html>
<html lang="ru">
  <head>
    <meta charset="utf-8" />
    <title>notifier API</title>
    <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist/swagger-ui.css" />
  </head>
  <body>
    <div id="swagger-ui"></div>
    <script src="https://unpkg.com/swagger-ui-dist/swagger-ui-bundle.js"></script>
    <script>window.ui = SwaggerUIBundle({url: "/docs/openapi.yaml", dom_id: "#swagger-ui"});</script>
  </body>
</html>
`

// writeJSON пишет ответ и не добавляет ничего лишнего.
func writeJSON(c *gin.Context, status int, payload any) {
	c.JSON(status, payload)
}

// writePage пишет страницу журнала уведомлений.
func (a *api) writePage(c *gin.Context, data []notificationDTO, rows []domain.Notification, limit int) {
	var next *string
	if len(rows) == limit && len(rows) > 0 {
		cursor := encodeCursor(rows[len(rows)-1].ID.Int64())
		next = &cursor
	}

	writeJSON(c, nethttp.StatusOK, pageResponse[notificationDTO]{Data: data, NextCursor: next})
}

// writePushPage пишет страницу журнала push.
func (a *api) writePushPage(c *gin.Context, data []pushMessageDTO, rows []ports.PushRecord, limit int) {
	var next *string
	if len(rows) == limit && len(rows) > 0 {
		cursor := encodeCursor(rows[len(rows)-1].ID)
		next = &cursor
	}

	writeJSON(c, nethttp.StatusOK, pageResponse[pushMessageDTO]{Data: data, NextCursor: next})
}

// pageLimitValue читает размер страницы: по умолчанию из конфигурации.
func (a *api) pageLimitValue(c *gin.Context) (int, bool) {
	raw := strings.TrimSpace(c.Query("limit"))
	if raw == "" {
		return a.pageLimit, true
	}

	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 || value > a.maxPageLimit {
		a.respondProblem(c, codeValidationFailed, fieldError("limit", string(codeValidationFailed)))
		return 0, false
	}

	return value, true
}

// cursorValue читает курсор страницы.
func (a *api) cursorValue(c *gin.Context) (*int64, bool) {
	id, present, valid := decodeCursor(c.Query("cursor"))
	if !valid {
		a.respondProblem(c, codeInvalidCursor, fieldError("cursor", string(codeInvalidCursor)))
		return nil, false
	}
	if !present {
		return nil, true
	}

	return &id, true
}

// idParam читает идентификатор из пути.
func (a *api) idParam(c *gin.Context) (int64, bool) {
	value, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || value <= 0 {
		a.respondProblem(c, codeValidationFailed, fieldError("id", string(codeValidationFailed)))
		return 0, false
	}

	return value, true
}

// queryUserID читает обязательный идентификатор получателя.
func (a *api) queryUserID(c *gin.Context) (int64, bool) {
	value, err := strconv.ParseInt(strings.TrimSpace(c.Query("user_id")), 10, 64)
	if err != nil || value <= 0 {
		a.respondProblem(c, codeValidationFailed, fieldError("user_id", string(codeValidationFailed)))
		return 0, false
	}

	return value, true
}

// queryID читает необязательный числовой фильтр.
func (a *api) queryID(c *gin.Context, name string) (*domain.OrderID, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, true
	}

	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		a.respondProblem(c, codeValidationFailed, fieldError(name, string(codeValidationFailed)))
		return nil, false
	}

	orderID := domain.OrderID(strconv.FormatInt(value, 10))
	return &orderID, true
}

// queryRecipient читает необязательный фильтр получателя.
func (a *api) queryRecipient(c *gin.Context, name string) (*domain.RecipientID, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, true
	}

	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		a.respondProblem(c, codeValidationFailed, fieldError(name, string(codeValidationFailed)))
		return nil, false
	}

	recipientID := domain.RecipientID(value)
	return &recipientID, true
}

// queryMoment читает необязательный момент времени в формате RFC 3339.
func (a *api) queryMoment(c *gin.Context, name string) (*time.Time, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, true
	}

	value, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		a.respondProblem(c, codeValidationFailed, fieldError(name, string(codeValidationFailed)))
		return nil, false
	}

	return &value, true
}

// roleFromQuery читает необязательную роль получателя.
func (a *api) roleFromQuery(c *gin.Context) (*domain.RecipientRole, bool) {
	return a.roleFromValue(c, c.Query("role"))
}

// roleFromValue разбирает роль получателя.
func (a *api) roleFromValue(c *gin.Context, raw string) (*domain.RecipientRole, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, true
	}

	role, err := domain.ParseRecipientRole(value)
	if err != nil {
		a.respondProblem(c, codeValidationFailed, fieldError("role", string(codeValidationFailed)))
		return nil, false
	}

	return &role, true
}

// decodeJSON читает тело запроса в структуру с понятным отказом.
func (a *api) decodeJSON(c *gin.Context, target any) bool {
	decoder := json.NewDecoder(c.Request.Body)

	if err := decoder.Decode(target); err != nil {
		if isBodyTooLarge(err) {
			a.respondProblem(c, codeRequestTooLarge)
			return false
		}
		a.respondProblem(c, codeValidationFailed, fieldError("body", string(codeValidationFailed)))
		return false
	}

	return true
}

// failed переводит ошибку сценария в ответ единого формата.
//
// Просроченный контекст не превращается в ошибку обработчика: ответит слой
// ограничения времени запроса.
func (a *api) failed(c *gin.Context, err error) {
	if errors.Is(err, context.DeadlineExceeded) || c.Request.Context().Err() != nil {
		return
	}

	var problems *domain.PreferenceProblems
	if errors.As(err, &problems) {
		fields := make([]ProblemField, 0, len(problems.Problems))
		for _, problem := range problems.Problems {
			fields = append(fields, rowError(problem.Row, problem.Field, problem.Code.String()))
		}

		a.respondProblem(c, codeValidationFailed, fields...)
		return
	}

	a.respondProblem(c, codeForError(err))
}

// codeForError переводит доменную ошибку в машинный код API.
func codeForError(err error) apiCode {
	switch {
	case errors.Is(err, domain.ErrAlreadySent):
		return codeNotificationAlreadySent
	case errors.Is(err, domain.ErrDlqNotFound):
		return codeDlqNotFound
	case errors.Is(err, domain.ErrDlqAlreadyResolved):
		return codeDlqAlreadyResolved
	case errors.Is(err, domain.ErrDeviceTokenInvalid):
		return codeDeviceTokenInvalid
	case errors.Is(err, domain.ErrDeviceTokenUnknown):
		return codeDeviceTokenUnknown
	case errors.Is(err, domain.ErrTelegramLinkInvalid):
		return codeTelegramLinkInvalid
	case errors.Is(err, domain.ErrTelegramLinkExpired):
		return codeTelegramLinkExpired
	case errors.Is(err, domain.ErrTelegramBindingAbsent):
		return codeTelegramBindingAbsent
	case errors.Is(err, domain.ErrTelegramChannelDisabled):
		return codeTelegramChannelDisabled
	case errors.Is(err, ports.ErrNotFound), errors.Is(err, domain.ErrRecipientUnknown):
		return codeNotFound
	case errors.Is(err, domain.ErrInvalidValue):
		return codeValidationFailed
	default:
		return codeInternalError
	}
}
