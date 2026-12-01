package observability_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/sergey126992/courier-notifier/internal/observability"
)

func decodeRecord(t *testing.T, buffer *bytes.Buffer) map[string]any {
	t.Helper()

	var record map[string]any
	if err := json.Unmarshal(buffer.Bytes(), &record); err != nil {
		t.Fatalf("журнал не является JSON: %v (%s)", err, buffer.String())
	}
	return record
}

func TestLoggerDropsForbiddenFields(t *testing.T) {
	t.Parallel()

	var buffer bytes.Buffer
	logger := observability.NewLogger(&buffer, slog.LevelInfo)

	logger.Info("Попытка отправки.",
		"email", "user@example.com",
		"token", "secret-token",
		"phone", "+7 900 000-00-00",
		"notification_id", 501,
	)

	record := decodeRecord(t, &buffer)

	for _, forbidden := range []string{"email", "token", "phone"} {
		if _, ok := record[forbidden]; ok {
			t.Errorf("запрещённое поле %q осталось в записи: %s", forbidden, buffer.String())
		}
	}
	if strings.Contains(buffer.String(), "user@example.com") || strings.Contains(buffer.String(), "secret-token") {
		t.Errorf("значение запрещённого поля попало в журнал: %s", buffer.String())
	}
}

func TestLoggerKeepsAllowedFieldsWithTypes(t *testing.T) {
	t.Parallel()

	var buffer bytes.Buffer
	logger := observability.NewLogger(&buffer, slog.LevelInfo)

	logger.Info("Отправка завершена.",
		"correlation_id", "req-0123456789abcdef",
		"notification_id", 501,
		"channel", "email",
		"status", "sent",
		"attempt", 2,
		"duration_ms", int64(37),
		"error_code", "",
	)

	record := decodeRecord(t, &buffer)

	if record["msg"] != "Отправка завершена." {
		t.Errorf("сообщение = %v", record["msg"])
	}
	if record["level"] != "INFO" {
		t.Errorf("уровень = %v", record["level"])
	}
	if record["correlation_id"] != "req-0123456789abcdef" {
		t.Errorf("correlation_id = %v", record["correlation_id"])
	}
	if record["notification_id"] != float64(501) {
		t.Errorf("notification_id = %v", record["notification_id"])
	}
	if record["attempt"] != float64(2) {
		t.Errorf("attempt = %v", record["attempt"])
	}
	if record["duration_ms"] != float64(37) {
		t.Errorf("duration_ms = %v", record["duration_ms"])
	}
	if _, ok := record["time"]; !ok {
		t.Error("в записи нет времени")
	}
}

func TestLoggerDropsGroupsAndNonScalars(t *testing.T) {
	t.Parallel()

	var buffer bytes.Buffer
	logger := observability.NewLogger(&buffer, slog.LevelInfo)

	logger.Info("Событие.",
		slog.Group("contact", "email", "user@example.com"),
		"status", strings.NewReader("secret"),
	)

	record := decodeRecord(t, &buffer)

	if _, ok := record["contact"]; ok {
		t.Errorf("группа осталась в записи: %s", buffer.String())
	}
	if _, ok := record["status"]; ok {
		t.Errorf("нескалярное значение осталось в записи: %s", buffer.String())
	}
}

func TestLoggerRedactsMessage(t *testing.T) {
	t.Parallel()

	var buffer bytes.Buffer
	logger := observability.NewLogger(&buffer, slog.LevelInfo)

	logger.Info("Не удалось отправить на user@example.com")

	record := decodeRecord(t, &buffer)
	message, _ := record["msg"].(string)

	if strings.Contains(message, "user@example.com") {
		t.Errorf("адрес остался в сообщении: %s", message)
	}
	if !strings.Contains(message, "[redacted-email]") {
		t.Errorf("ожидалась замена адреса: %s", message)
	}
}

func TestCorrelationRoundTrip(t *testing.T) {
	t.Parallel()

	ctx := observability.WithCorrelation(context.Background(), "req-abc123456789")
	if got := observability.CorrelationFrom(ctx); got != "req-abc123456789" {
		t.Fatalf("идентификатор из контекста = %q", got)
	}

	attr := observability.CorrelationAttr(ctx)
	if attr.Key != observability.FieldCorrelationID {
		t.Errorf("поле идентификатора = %q", attr.Key)
	}
}

func TestEnsureCorrelationGeneratesOnce(t *testing.T) {
	t.Parallel()

	ctx, first := observability.EnsureCorrelation(context.Background())
	if first == "" {
		t.Fatal("идентификатор не создан")
	}
	if !observability.IsValidCorrelationID(first) {
		t.Errorf("идентификатор не проходит проверку формата: %q", first)
	}

	_, second := observability.EnsureCorrelation(ctx)
	if second != first {
		t.Errorf("идентификатор пересоздан: %q и %q", first, second)
	}
}

func TestIsValidCorrelationID(t *testing.T) {
	t.Parallel()

	cases := map[string]bool{
		"req-0123456789abcdef":   true,
		"short":                  false,
		"has space and tab\t":    false,
		"":                       false,
		strings.Repeat("a", 129): false,
	}

	for value, want := range cases {
		if got := observability.IsValidCorrelationID(value); got != want {
			t.Errorf("IsValidCorrelationID(%q) = %v, ожидалось %v", value, got, want)
		}
	}
}
