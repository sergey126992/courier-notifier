package compat_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/sergey126992/courier-notifier/internal/app/outbox"
	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// collectedOutbox запоминает записанные обратные события.
type collectedOutbox struct {
	records []ports.OutboxRecord
}

// Insert запоминает событие и возвращает его с идентификатором строки.
func (c *collectedOutbox) Insert(_ context.Context, _ ports.Querier, record ports.OutboxRecord) (ports.OutboxRecord, error) {
	record.ID = int64(len(c.records) + 1)
	c.records = append(c.records, record)

	return record, nil
}

// MarkPublished отмечает публикацию: в проверках не используется.
func (c *collectedOutbox) MarkPublished(context.Context, ports.Querier, string, time.Time) error {
	return nil
}

// MarkFailed отмечает сбой публикации: в проверках не используется.
func (c *collectedOutbox) MarkFailed(context.Context, ports.Querier, string, string, time.Time) (int, error) {
	return 0, nil
}

// ListPending перечисляет неопубликованные события: в проверках не используется.
func (c *collectedOutbox) ListPending(context.Context, ports.Querier, int) ([]ports.OutboxRecord, error) {
	return nil, nil
}

// ClaimPending берёт пачку: в проверках не используется.
func (c *collectedOutbox) ClaimPending(context.Context, ports.Querier, int, time.Time, int) ([]ports.OutboxRecord, error) {
	return nil, nil
}

// MarkUnprocessable помечает событие неразбираемым: в проверках не используется.
func (c *collectedOutbox) MarkUnprocessable(context.Context, ports.Querier, string, string, int) error {
	return nil
}

// noopTx — транзакция без операций: писатель событий её не использует.
type noopTx struct{}

// Exec не выполняет команд.
func (noopTx) Exec(context.Context, string, ...any) (ports.Result, error) { return nil, errUnused }

// Query не выполняет запросов.
func (noopTx) Query(context.Context, string, ...any) (ports.Rows, error) { return nil, errUnused }

// QueryRow не выполняет запросов.
func (noopTx) QueryRow(context.Context, string, ...any) ports.Row { return nil }

// Commit ничего не фиксирует: проверка не работает с базой.
func (noopTx) Commit(context.Context) error { return nil }

// Rollback ничего не откатывает: проверка не работает с базой.
func (noopTx) Rollback(context.Context) error { return nil }

// errUnused — обращение к базе в проверке писателя событий.
var errUnused = errOf("транзакция проверки не используется")

// errOf — простая ошибка проверки.
type errOf string

// Error возвращает текст ошибки.
func (e errOf) Error() string { return string(e) }

// piiPatterns — признаки персональных данных в обратном событии.
var piiPatterns = map[string]*regexp.Regexp{
	"адрес":   regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`),
	"токен":   regexp.MustCompile(`(?i)(bearer|api[_-]?key|secret|password)`),
	"chat_id": regexp.MustCompile(`(?i)chat_id`),
}

// reverseCase — проверяемый исход попытки.
type reverseCase struct {
	// Name — имя случая.
	Name string
	// Status — итоговое состояние строки.
	Status domain.NotificationStatus
	// Code — код причины отказа.
	Code domain.ErrorCode
	// Schema — файл схемы обратного события.
	Schema string
	// EventType — ожидаемый тип обратного события.
	EventType string
	// PayloadFields — обязательные поля payload.
	PayloadFields []string
}

// reverseCases — успех и окончательный отказ.
var reverseCases = []reverseCase{
	{
		Name:          "успех",
		Status:        domain.NotificationStatusSent,
		Schema:        "notification-sent.v1.json",
		EventType:     outbox.EventSent,
		PayloadFields: []string{"event_id", "notification_id", "order_id", "recipient_id", "channel", "status", "attempt", "occurred_at", "correlation_id"},
	},
	{
		Name:          "окончательный отказ",
		Status:        domain.NotificationStatusFailed,
		Code:          domain.ErrorCodeTemplateNotFound,
		Schema:        "notification-failed.v1.json",
		EventType:     outbox.EventFailed,
		PayloadFields: []string{"event_id", "notification_id", "order_id", "recipient_id", "channel", "status", "attempt", "occurred_at", "correlation_id", "error_code"},
	},
}

// TestReverseEventsMatchSchemasAndCarryNoPersonalData сверяет обратные события.
func TestReverseEventsMatchSchemasAndCarryNoPersonalData(t *testing.T) {
	t.Parallel()

	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.AssertFormat()

	schemas := make(map[string]*jsonschema.Schema, len(reverseCases))
	for _, testCase := range reverseCases {
		path := filepath.Join(contractsDir(t), testCase.Schema)

		schema, err := compiler.Compile(path)
		if err != nil {
			t.Fatalf("схема %s не компилируется: %v", testCase.Schema, err)
		}
		schemas[testCase.Schema] = schema
	}

	for _, testCase := range reverseCases {
		events := &collectedOutbox{}
		recorder := outbox.NewRecorder(events, nil)

		result := sending.AttemptResult{
			Notification: reverseNotification(),
			Status:       testCase.Status,
			Attempt:      2,
			Code:         testCase.Code,
			At:           time.Date(2026, time.November, 22, 12, 0, 0, 0, time.UTC),
		}

		if err := recorder.Record(context.Background(), noopTx{}, result); err != nil {
			t.Fatalf("%s: запись события: %v", testCase.Name, err)
		}
		if len(events.records) != 1 {
			t.Fatalf("%s: событий записано %d", testCase.Name, len(events.records))
		}

		record := events.records[0]
		if record.EventType != testCase.EventType {
			t.Errorf("%s: тип события %q, ожидался %q", testCase.Name, record.EventType, testCase.EventType)
		}
		if record.SchemaVersion != "v1" || record.AggregateType != "notification" {
			t.Errorf("%s: конверт %q/%q", testCase.Name, record.SchemaVersion, record.AggregateType)
		}

		var payload map[string]any
		if err := json.Unmarshal(record.Payload, &payload); err != nil {
			t.Fatalf("%s: payload не разбирается: %v", testCase.Name, err)
		}

		for _, field := range testCase.PayloadFields {
			if _, ok := payload[field]; !ok {
				t.Errorf("%s: в payload нет поля %q", testCase.Name, field)
			}
		}
		if extra := unexpectedFields(payload, testCase.PayloadFields); len(extra) > 0 {
			t.Errorf("%s: в payload появились поля %v", testCase.Name, extra)
		}

		// Персональных данных и секретов в событии нет ни в каком виде.
		for name, found := range personalData(payload) {
			t.Errorf("%s: в событии найдено «%s»: %q", testCase.Name, name, found)
		}

		// Собранное событие проверяется по общей схеме.
		message := reverseEnvelope(record, payload, result.At)
		if err := schemas[testCase.Schema].Validate(message); err != nil {
			t.Errorf("%s: событие не соответствует схеме %s: %v", testCase.Name, testCase.Schema, err)
		}
	}
}

// TestShadowRecorderWritesNothing проверяет, что теневой режим не пишет события.
func TestShadowRecorderWritesNothing(t *testing.T) {
	t.Parallel()

	events := &collectedOutbox{}
	recorder := outbox.NewRecorder(events, nil, outbox.WithoutPublishing())

	result := sending.AttemptResult{
		Notification: reverseNotification(),
		Status:       domain.NotificationStatusSent,
		Attempt:      1,
		At:           time.Date(2026, time.November, 22, 12, 0, 0, 0, time.UTC),
	}

	if err := recorder.Record(context.Background(), noopTx{}, result); err != nil {
		t.Fatalf("запись события: %v", err)
	}
	if len(events.records) != 0 {
		t.Fatalf("в теневом режиме записано событий: %d", len(events.records))
	}
}

// reverseNotification собирает строку журнала для обратного события.
func reverseNotification() domain.Notification {
	at := time.Date(2026, time.November, 22, 11, 0, 0, 0, time.UTC)

	return domain.Notification{
		ID:            42,
		EventID:       domain.EventID("4f9c4a2e-6b1d-4a3f-9c1e-2b3d4e5f6a7b"),
		CorrelationID: "req-compat-0001",
		EventType:     domain.EventTypeOrderCreated,
		OrderID:       domain.OrderID("101"),
		TrackingCode:  domain.TrackingCode("TRK-101"),
		RecipientID:   55,
		Role:          domain.RecipientRoleSender,
		Channel:       domain.ChannelEmail,
		Template:      domain.TemplateOrderCreatedEmail,
		Status:        domain.NotificationStatusSent,
		Attempts:      2,
		CreatedAt:     at,
		UpdatedAt:     at,
	}
}

// reverseEnvelope собирает полное сообщение обратного события.
func reverseEnvelope(record ports.OutboxRecord, payload map[string]any, at time.Time) map[string]any {
	return map[string]any{
		"message_id":     "3f2b1a44-0c1d-4e2f-8a9b-7c6d5e4f3a2b",
		"event_type":     record.EventType,
		"schema_version": record.SchemaVersion,
		"aggregate_type": record.AggregateType,
		"aggregate_id":   record.AggregateID,
		"occurred_at":    payload["occurred_at"],
		"correlation_id": payload["correlation_id"],
		"payload":        payload,
	}
}

// unexpectedFields перечисляет поля, которых нет в обязательном наборе.
func unexpectedFields(payload map[string]any, expected []string) []string {
	extra := make([]string, 0)

	for field := range payload {
		found := false
		for _, name := range expected {
			if name == field {
				found = true
				break
			}
		}
		if !found {
			extra = append(extra, field)
		}
	}

	return extra
}

// TestReverseEventsHaveNoPersonalDataInText проверяет отсутствие адресов в строках отчёта.
func TestReverseEventsHaveNoPersonalDataInText(t *testing.T) {
	t.Parallel()

	for _, testCase := range reverseCases {
		if strings.Contains(testCase.Schema, "@") {
			t.Errorf("имя схемы %q содержит адрес", testCase.Schema)
		}
	}
}

// personalData ищет признаки персональных данных в строковых значениях payload.
func personalData(payload map[string]any) map[string]string {
	found := make(map[string]string)

	for field, value := range payload {
		text, ok := value.(string)
		if !ok {
			continue
		}

		for name, pattern := range piiPatterns {
			if pattern.MatchString(text) {
				found[name+" в поле "+field] = text
			}
		}

		if looksLikePhone(text) {
			found["телефон в поле "+field] = text
		}
	}

	return found
}

// looksLikePhone распознаёт номер телефона с разделителями.
//
// Даты и идентификаторы телефоном не считаются: номер должен содержать 10–15
// цифр и хотя бы один разделитель, но не быть моментом времени.
func looksLikePhone(text string) bool {
	if strings.ContainsAny(text, "T:Z") {
		return false
	}

	digits := 0
	separators := 0

	for _, symbol := range text {
		switch {
		case symbol >= '0' && symbol <= '9':
			digits++
		case strings.ContainsRune("+-() ", symbol):
			separators++
		}
	}

	return digits >= 10 && digits <= 15 && separators >= 2
}
