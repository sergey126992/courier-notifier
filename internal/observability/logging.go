// Package observability содержит структурный журнал сервиса, белый список
// полей контекста и перенос сквозного идентификатора.
//
// Журнал пишется в stderr одной JSON-записью на строку. В записи остаются
// только технические поля из белого списка: адрес, телефон, токен, тело письма
// и содержимое push не попадают в журнал даже при ошибке в вызывающем коде.
// Фильтрация выполняется в обработчике (ReplaceAttr), а не в местах вызова.
package observability

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
)

// Имена разрешённых полей контекста журнала.
const (
	FieldCorrelationID  = "correlation_id"
	FieldEventID        = "event_id"
	FieldNotificationID = "notification_id"
	FieldOrderID        = "order_id"
	FieldRecipientID    = "recipient_id"
	FieldChannel        = "channel"
	FieldStatus         = "status"
	FieldAttempt        = "attempt"
	FieldErrorCode      = "error_code"
	FieldDurationMS     = "duration_ms"
	FieldRoutingKey     = "routing_key"
	FieldQueue          = "queue"
	FieldReceived       = "received"
	FieldProcessed      = "processed"
	FieldSkipped        = "skipped"
	FieldInvalid        = "invalid"
	FieldReturned       = "returned"
	FieldDeadLettered   = "dead_lettered"
	FieldMethod         = "method"
	FieldRoute          = "route"
	// FieldSenderEnabled — признак включённой отправки.
	FieldSenderEnabled = "sender_enabled"
	// FieldPublishReverseEvents — признак включённой публикации обратных событий.
	FieldPublishReverseEvents = "publish_reverse_events"
	// FieldVersion — версия сборки сервиса.
	FieldVersion = "version"
)

// allowedFields — закрытый белый список полей контекста.
var allowedFields = []string{
	FieldCorrelationID,
	FieldEventID,
	FieldNotificationID,
	FieldOrderID,
	FieldRecipientID,
	FieldChannel,
	FieldStatus,
	FieldAttempt,
	FieldErrorCode,
	FieldDurationMS,
	FieldRoutingKey,
	FieldQueue,
	FieldReceived,
	FieldProcessed,
	FieldSkipped,
	FieldInvalid,
	FieldReturned,
	FieldDeadLettered,
	FieldMethod,
	FieldRoute,
	FieldSenderEnabled,
	FieldPublishReverseEvents,
	FieldVersion,
}

// emailPattern и phonePattern вычищают персональные данные из текста сообщения.
var (
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	phonePattern = regexp.MustCompile(`\+?\d[\d\s().\-]{8,}\d`)
)

// NewLogger собирает структурный журнал в формате JSON с белым списком полей.
func NewLogger(w io.Writer, level slog.Level) *slog.Logger {
	opts := &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: replaceAttr,
	}
	return slog.New(slog.NewJSONHandler(w, opts))
}

// replaceAttr оставляет служебные ключи записи и разрешённые поля контекста,
// всё остальное отбрасывается.
func replaceAttr(groups []string, attr slog.Attr) slog.Attr {
	switch attr.Key {
	case slog.TimeKey, slog.LevelKey:
		return attr
	case slog.MessageKey:
		return slog.String(slog.MessageKey, Redact(fmt.Sprint(attr.Value.Any())))
	}

	// Группы целиком отбрасываются: вложенные поля не входят в белый список.
	if len(groups) > 0 {
		return slog.Attr{}
	}

	if !isAllowedField(attr.Key) {
		return slog.Attr{}
	}

	value, ok := scalar(attr)
	if !ok {
		return slog.Attr{}
	}

	return value
}

// scalar пропускает только скалярные значения: структуры и указатели могут
// нести лишние данные, поэтому они отбрасываются.
func scalar(attr slog.Attr) (slog.Attr, bool) {
	switch attr.Value.Kind() {
	case slog.KindString, slog.KindInt64, slog.KindUint64, slog.KindFloat64, slog.KindBool, slog.KindDuration, slog.KindTime:
		return attr, true
	case slog.KindAny:
		if text, ok := attr.Value.Any().(string); ok {
			return slog.String(attr.Key, text), true
		}
		return slog.Attr{}, false
	default:
		return slog.Attr{}, false
	}
}

// isAllowedField сообщает, входит ли поле в белый список.
func isAllowedField(name string) bool {
	for _, allowed := range allowedFields {
		if allowed == name {
			return true
		}
	}
	return false
}

// Redact заменяет адрес электронной почты и телефон в тексте сообщения.
func Redact(message string) string {
	message = emailPattern.ReplaceAllString(message, "[redacted-email]")
	message = phonePattern.ReplaceAllString(message, "[redacted-phone]")
	return message
}

// correlationKey — ключ контекста для сквозного идентификатора.
type correlationKey struct{}

// WithCorrelation кладёт сквозной идентификатор в контекст.
func WithCorrelation(ctx context.Context, correlationID string) context.Context {
	return context.WithValue(ctx, correlationKey{}, correlationID)
}

// CorrelationFrom возвращает идентификатор из контекста или пустую строку.
func CorrelationFrom(ctx context.Context) string {
	value, _ := ctx.Value(correlationKey{}).(string)
	return value
}

// CorrelationAttr возвращает поле журнала с идентификатором, если он известен.
func CorrelationAttr(ctx context.Context) slog.Attr {
	correlationID := CorrelationFrom(ctx)
	if correlationID == "" {
		return slog.Attr{}
	}
	return slog.String(FieldCorrelationID, correlationID)
}

// EnsureCorrelation возвращает контекст с идентификатором: существующий
// сохраняется, иначе создаётся новый.
func EnsureCorrelation(ctx context.Context) (context.Context, string) {
	if correlationID := CorrelationFrom(ctx); correlationID != "" {
		return ctx, correlationID
	}

	correlationID := NewCorrelationID()
	return WithCorrelation(ctx, correlationID), correlationID
}

// NewCorrelationID создаёт идентификатор вне HTTP-запроса.
func NewCorrelationID() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		// Криптогенератор недоступен — идентификатор всё равно должен быть,
		// поэтому используется резервное значение без секретов.
		return "correlation-unavailable"
	}
	return hex.EncodeToString(buffer)
}

// IsValidCorrelationID проверяет формат внешнего идентификатора запроса.
func IsValidCorrelationID(value string) bool {
	if len(value) < 8 || len(value) > 128 {
		return false
	}
	for _, symbol := range value {
		switch {
		case symbol >= 'a' && symbol <= 'z',
			symbol >= 'A' && symbol <= 'Z',
			symbol >= '0' && symbol <= '9',
			strings.ContainsRune("_.:-", symbol):
		default:
			return false
		}
	}
	return true
}
