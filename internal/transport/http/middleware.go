package http

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	nethttp "net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/sergey126992/courier-notifier/internal/observability"
)

// HeaderRequestID — заголовок сквозного идентификатора запроса.
const HeaderRequestID = "X-Request-Id"

// HeaderTelegramSecret — заголовок секрета вебхука Telegram.
const HeaderTelegramSecret = "X-Telegram-Bot-Api-Secret-Token" //nolint:gosec // имя заголовка, а не секрет

// requestID переносит X-Request-Id в контекст и журнал, при необходимости создаёт новый.
func requestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		correlationID := c.GetHeader(HeaderRequestID)
		if !observability.IsValidCorrelationID(correlationID) {
			correlationID = observability.NewCorrelationID()
		}

		ctx := observability.WithCorrelation(c.Request.Context(), correlationID)
		c.Request = c.Request.WithContext(ctx)
		c.Writer.Header().Set(HeaderRequestID, correlationID)

		c.Next()
	}
}

// accessLog пишет одну запись о запросе с разрешёнными полями.
//
// Строка запроса и заголовок авторизации в журнал не попадают: в записи
// только метод, шаблон маршрута, код ответа, длительность и идентификатор.
func accessLog(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		if logger == nil {
			c.Next()
			return
		}

		started := time.Now()
		c.Next()

		ctx := c.Request.Context()
		attrs := []any{
			slog.String(observability.FieldMethod, c.Request.Method),
			slog.String(observability.FieldRoute, routeTemplate(c)),
			slog.String(observability.FieldStatus, strconv.Itoa(c.Writer.Status())),
			slog.Int64(observability.FieldDurationMS, time.Since(started).Milliseconds()),
		}
		if attr := observability.CorrelationAttr(ctx); attr.Key != "" {
			attrs = append(attrs, attr)
		}

		logger.InfoContext(ctx, "HTTP-запрос обработан.", attrs...)
	}
}

// routeTemplate возвращает шаблон маршрута: сырые пути в журнал не попадают.
func routeTemplate(c *gin.Context) string {
	if path := c.FullPath(); path != "" {
		return path
	}

	return "unmatched"
}

// tokenAuth проверяет сервисный токен постоянным по времени сравнением.
//
// Без токена и с неверным токеном ответ одинаковый: 401 без деталей.
func (a *api) tokenAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		provided := bearerToken(c.GetHeader("Authorization"))

		if a.apiToken == "" || provided == "" ||
			subtle.ConstantTimeCompare([]byte(a.apiToken), []byte(provided)) != 1 {
			a.respondProblem(c, codeInvalidServiceToken)
			c.Abort()

			return
		}

		c.Next()
	}
}

// bearerToken выделяет значение токена из заголовка Authorization.
func bearerToken(header string) string {
	const prefix = "Bearer "

	value := strings.TrimSpace(header)
	if len(value) <= len(prefix) || !strings.EqualFold(value[:len(prefix)], prefix) {
		return ""
	}

	return strings.TrimSpace(value[len(prefix):])
}

// requestMetrics учитывает обращения к служебному интерфейсу.
//
// Метки — шаблон маршрута, метод и код ответа: сырой путь с идентификаторами
// в метки не попадает. Ошибка учёта не ломает ответ.
func (a *api) requestMetrics() gin.HandlerFunc {
	return func(c *gin.Context) {
		if a.metrics == nil {
			c.Next()
			return
		}

		started := time.Now()
		c.Next()

		a.metrics.ObserveHTTP(routeTemplate(c), c.Request.Method, c.Writer.Status(), time.Since(started))
	}
}

// requestTimeout ограничивает обработку запроса.
//
// Долгий запрос прерывается понятным отказом «сервис недоступен».
func (a *api) timeoutMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if a.requestTimeout <= 0 {
			c.Next()
			return
		}

		ctx, cancel := context.WithTimeout(c.Request.Context(), a.requestTimeout)
		defer cancel()

		c.Request = c.Request.WithContext(ctx)
		c.Next()

		if ctx.Err() != nil {
			a.respondProblem(c, codeServiceUnavailable)
		}
	}
}

// bodyLimit ограничивает размер тела запроса.
func (a *api) bodyLimitMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if a.bodyLimit > 0 && c.Request.Body != nil {
			c.Request.Body = nethttp.MaxBytesReader(c.Writer, c.Request.Body, a.bodyLimit)
		}

		c.Next()
	}
}

// isBodyTooLarge сообщает, что тело запроса превысило предел.
func isBodyTooLarge(err error) bool {
	var maxErr *nethttp.MaxBytesError
	return errors.As(err, &maxErr)
}
