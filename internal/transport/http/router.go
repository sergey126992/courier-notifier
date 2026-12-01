// Package http содержит служебный HTTP-сервер сервиса на Gin.
//
// Маршруты /health и /ready открыты без токена и отдают только факты.
// Служебные маршруты /api/v1/** закрыты сервисным токеном, вебхук Telegram —
// секретом заголовка и существует только в режиме вебхука. Ошибки любого
// маршрута приходят в едином формате problem+json без внутренних подробностей.
package http

import (
	"context"
	"io"
	"log/slog"
	nethttp "net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/observability/health"
	"github.com/sergey126992/courier-notifier/internal/observability/metrics"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// defaultProblemTypeBase — база адресов типов ошибок по умолчанию.
const defaultProblemTypeBase = "https://notifier.local/problems"

// HealthReporter отдаёт снимок состояния сервиса.
type HealthReporter interface {
	Report(ctx context.Context) health.Report
}

// Options — зависимости служебного сервера.
type Options struct {
	// Health — состояние зависимостей.
	Health HealthReporter
	// Logger — структурный журнал без персональных данных.
	Logger *slog.Logger
	// Mode — режим Gin; пустое значение включает release.
	Mode string
	// ProblemTypeBase — база адресов типов ошибок.
	ProblemTypeBase string
	// APIToken — сервисный токен служебных маршрутов.
	APIToken string
	// PageLimit и MaxPageLimit — размер страницы журналов.
	PageLimit    int
	MaxPageLimit int
	// RequestTimeout ограничивает обработку запроса.
	RequestTimeout time.Duration
	// BodyLimitBytes ограничивает тело запроса.
	BodyLimitBytes int64
	// MetricsEnabled включает маршрут метрик.
	MetricsEnabled bool
	// DevMode включает интерактивную документацию.
	DevMode bool
	// Queries — база для чтения журналов и настроек.
	Queries ports.Querier
	// Notifications — чтение журнала уведомлений.
	Notifications NotificationJournal
	// PushMessages — чтение журнала push.
	PushMessages PushJournal
	// Dlq — чтение очереди отказов.
	Dlq DlqJournal
	// Retrier — ручной повтор уведомления.
	Retrier NotificationRetrier
	// DlqReplayer — повтор записи очереди отказов.
	DlqReplayer DlqReplayer
	// Preferences — настройки получателя.
	Preferences PreferencesService
	// Links — привязка Telegram.
	Links BindingService
	// Devices — токены устройств.
	Devices DeviceService
	// Webhook — приём апдейтов бота; nil в режиме опроса.
	Webhook WebhookHandler
	// Ready — готовность принимать трафик; nil означает те же проверки, что и живость.
	Ready HealthReporter
	// Metrics — реестр показателей; nil отключает экспорт.
	Metrics *metrics.Registry
}

// api — обработчики с явными зависимостями.
type api struct {
	reporter       HealthReporter
	logger         *slog.Logger
	problems       string
	queries        ports.Querier
	notifications  NotificationJournal
	pushMessages   PushJournal
	dlq            DlqJournal
	retrier        NotificationRetrier
	dlqReplayer    DlqReplayer
	preferences    PreferencesService
	links          BindingService
	devices        DeviceService
	webhook        WebhookHandler
	readiness      HealthReporter
	metrics        *metrics.Registry
	apiToken       string
	pageLimit      int
	maxPageLimit   int
	requestTimeout time.Duration
	bodyLimit      int64
	metricsEnabled bool
	devMode        bool
}

// NewRouter собирает маршруты служебного HTTP-сервера.
func NewRouter(opts Options) *gin.Engine {
	mode := opts.Mode
	if mode == "" {
		mode = gin.ReleaseMode
	}
	gin.SetMode(mode)

	handler := &api{
		reporter:       opts.Health,
		logger:         opts.Logger,
		problems:       opts.ProblemTypeBase,
		queries:        opts.Queries,
		notifications:  opts.Notifications,
		pushMessages:   opts.PushMessages,
		dlq:            opts.Dlq,
		retrier:        opts.Retrier,
		dlqReplayer:    opts.DlqReplayer,
		preferences:    opts.Preferences,
		links:          opts.Links,
		devices:        opts.Devices,
		webhook:        opts.Webhook,
		readiness:      opts.Ready,
		metrics:        opts.Metrics,
		apiToken:       opts.APIToken,
		pageLimit:      opts.PageLimit,
		maxPageLimit:   opts.MaxPageLimit,
		requestTimeout: opts.RequestTimeout,
		bodyLimit:      opts.BodyLimitBytes,
		metricsEnabled: opts.MetricsEnabled,
		devMode:        opts.DevMode,
	}
	if handler.problems == "" {
		handler.problems = defaultProblemTypeBase
	}
	if handler.readiness == nil {
		handler.readiness = handler.reporter
	}
	if handler.pageLimit <= 0 {
		handler.pageLimit = 50
	}
	if handler.maxPageLimit < handler.pageLimit {
		handler.maxPageLimit = handler.pageLimit
	}

	router := gin.New()
	router.HandleMethodNotAllowed = true

	// Порядок слоёв: идентификатор запроса, восстановление после паники,
	// журнал обращений, учёт, ограничение времени и размера тела.
	router.Use(requestID())
	router.Use(gin.CustomRecoveryWithWriter(io.Discard, handler.recovery))
	router.Use(accessLog(opts.Logger))
	router.Use(handler.requestMetrics())
	router.Use(handler.timeoutMiddleware())
	router.Use(handler.bodyLimitMiddleware())

	router.GET("/health", handler.health)
	router.GET("/ready", handler.ready)

	service := router.Group("/api/v1")
	service.Use(handler.tokenAuth())
	{
		service.GET("/notifications", handler.listNotifications)
		service.POST("/notifications/:id/retry", handler.retryNotification)
		service.GET("/push-messages", handler.listPushMessages)
		service.GET("/dlq", handler.listDlq)
		service.POST("/dlq/:id/replay", handler.replayDlq)
		service.POST("/device-tokens", handler.registerDeviceToken)
		service.DELETE("/device-tokens/:id", handler.revokeDeviceToken)
		service.GET("/preferences", handler.showPreferences)
		service.PATCH("/preferences", handler.updatePreferences)
		service.POST("/channel-bindings/telegram/start", handler.startTelegram)
		service.POST("/channel-bindings/telegram/confirm", handler.confirmTelegram)
		service.DELETE("/channel-bindings/telegram", handler.revokeTelegram)
		service.GET("/channel-bindings", handler.indexBindings)
	}

	// Вебхук закрыт секретом заголовка, а не сервисным токеном, и существует
	// только в режиме вебхука: в режиме опроса маршрута нет.
	if handler.webhook != nil {
		router.POST("/api/v1/telegram/webhook", handler.telegramWebhook)
	}

	// Метрики закрыты тем же токеном и отключаемы конфигурацией.
	if handler.metricsEnabled {
		router.GET("/metrics", handler.tokenAuth(), handler.metricsHandler)
	}

	// Интерактивная документация поднимается только в окружении разработки.
	if handler.devMode {
		router.GET("/docs", handler.swaggerUI)
		router.GET("/docs/openapi.yaml", handler.openapiSpec)
	}

	router.NoRoute(handler.notFound)
	router.NoMethod(handler.methodNotAllowed)

	return router
}

// health отвечает состоянием зависимостей: 200 в норме, 503 при деградации.
func (a *api) health(c *gin.Context) {
	report := a.reporter.Report(c.Request.Context())

	status := nethttp.StatusOK
	if !report.Healthy() {
		status = nethttp.StatusServiceUnavailable

		if a.logger != nil {
			ctx := c.Request.Context()
			attrs := []any{slog.String(observability.FieldStatus, string(report.Status))}
			if attr := observability.CorrelationAttr(ctx); attr.Key != "" {
				attrs = append(attrs, attr)
			}
			a.logger.WarnContext(ctx, "Состояние сервиса деградировано.", attrs...)
		}
	}

	c.JSON(status, report.Body())
}

// ready отвечает на вопрос, можно ли направлять сервису работу.
func (a *api) ready(c *gin.Context) {
	report := a.readiness.Report(c.Request.Context())

	if !report.Healthy() {
		c.JSON(nethttp.StatusServiceUnavailable, gin.H{"status": "unavailable"})
		return
	}

	c.JSON(nethttp.StatusOK, gin.H{"status": "ready"})
}

// notFound отдаёт ошибку неизвестного маршрута в едином формате.
func (a *api) notFound(c *gin.Context) {
	a.respondProblem(c, codeNotFound)
}

// methodNotAllowed отдаёт ошибку неизвестного метода в едином формате.
func (a *api) methodNotAllowed(c *gin.Context) {
	a.respondProblem(c, codeMethodNotAllowed)
}

// recovery превращает панику в ошибку единого формата.
func (a *api) recovery(c *gin.Context, _ any) {
	if a.logger != nil {
		ctx := c.Request.Context()
		attrs := []any{slog.String(observability.FieldErrorCode, "panic")}
		if attr := observability.CorrelationAttr(ctx); attr.Key != "" {
			attrs = append(attrs, attr)
		}
		a.logger.ErrorContext(ctx, "Паника при обработке HTTP-запроса.", attrs...)
	}

	a.respondProblem(c, codeInternalError)
}
