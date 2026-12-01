package emit_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/sergey126992/courier-notifier/internal/app/emit"
)

// contractsRelative — каталог общих схем относительно корня модуля.
const contractsRelative = "../../../../courier/contracts/notifications"

// schemaFileByEventType — файл схемы для каждого типа события.
var schemaFileByEventType = map[string]string{
	"order.created":        "order-created.v1.json",
	"order.assigned":       "order-assigned.v1.json",
	"order.picked_up":      "order-picked-up.v1.json",
	"order.delivered":      "order-delivered.v1.json",
	"order.failed":         "order-failed.v1.json",
	"user.contact_changed": "user-contact-changed.v1.json",
}

// fixedTime — момент события в проверках.
var fixedTime = time.Date(2026, time.November, 22, 12, 0, 0, 0, time.UTC)

// compileSchema компилирует схему события.
func compileSchema(t *testing.T, file string) *jsonschema.Schema {
	t.Helper()

	path := filepath.Join(contractsRelative, file)

	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.AssertFormat()

	schema, err := compiler.Compile(path)
	if err != nil {
		t.Fatalf("схема %s не компилируется: %v", file, err)
	}

	return schema
}

// TestBuildMatchesSchemas проверяет конверты всех поддерживаемых событий.
func TestBuildMatchesSchemas(t *testing.T) {
	t.Parallel()

	compound := map[string]emit.Request{
		"order.created": {
			EventType: "order.created",
			OrderID:   101,
			SenderID:  7,
		},
		"order.assigned": {
			EventType: "order.assigned",
			OrderID:   101,
			SenderID:  7,
			CourierID: 55,
		},
		"order.picked_up": {
			EventType: "order.picked_up",
			OrderID:   101,
			SenderID:  7,
			CourierID: 55,
		},
		"order.delivered": {
			EventType: "order.delivered",
			OrderID:   101,
			SenderID:  7,
			CourierID: 55,
		},
		"order.failed": {
			EventType: "order.failed",
			OrderID:   101,
			SenderID:  7,
			CourierID: 55,
		},
		"user.contact_changed": {
			EventType: "user.contact_changed",
			UserID:    55,
			Email:     "user@example.test",
		},
	}

	for eventType, request := range compound {
		request.OccurredAt = fixedTime
		request.Now = func() time.Time { return fixedTime }

		event, err := emit.Build(request)
		if err != nil {
			t.Errorf("%s: событие не собрано: %v", eventType, err)
			continue
		}
		if event.EventType != eventType || event.SchemaVersion != "v1" {
			t.Errorf("%s: конверт %q/%q", eventType, event.EventType, event.SchemaVersion)
		}
		if event.MessageID == "" || event.CorrelationID == "" || event.OccurredAt.IsZero() {
			t.Errorf("%s: конверт не заполнен: %+v", eventType, event)
		}

		var document map[string]any
		if err := json.Unmarshal(event.Body, &document); err != nil {
			t.Fatalf("%s: тело не разбирается: %v", eventType, err)
		}

		if document["event_type"] != eventType || document["schema_version"] != "v1" {
			t.Errorf("%s: конверт события = %v", eventType, document["event_type"])
		}

		schema := compileSchema(t, schemaFileByEventType[eventType])
		if err := schema.Validate(document); err != nil {
			t.Errorf("%s: событие не соответствует схеме: %v", eventType, err)
		}
	}
}

// TestBuildRejectsBadRequests проверяет отказы утилиты.
func TestBuildRejectsBadRequests(t *testing.T) {
	t.Parallel()

	cases := map[string]emit.Request{
		"неизвестный тип":           {EventType: "order.unknown", OrderID: 1, SenderID: 1},
		"без заказа":                {EventType: "order.created", SenderID: 1},
		"без отправителя":           {EventType: "order.created", OrderID: 1},
		"без курьера":               {EventType: "order.delivered", OrderID: 1, SenderID: 1},
		"без общей схемы":           {EventType: "order.cancelled", OrderID: 1, SenderID: 1, CourierID: 2},
		"контакты без пользователя": {EventType: "user.contact_changed", Email: "user@example.test"},
		"контакты без адреса":       {EventType: "user.contact_changed", UserID: 5},
	}

	for name, request := range cases {
		if _, err := emit.Build(request); err == nil {
			t.Errorf("%s: запрос принят", name)
		}
	}
}

// TestBuildHasNoPersonalDataInOrderEvents проверяет отсутствие адресов в событиях заказа.
func TestBuildHasNoPersonalDataInOrderEvents(t *testing.T) {
	t.Parallel()

	event, err := emit.Build(emit.Request{
		EventType:  "order.delivered",
		OrderID:    101,
		SenderID:   7,
		CourierID:  55,
		OccurredAt: fixedTime,
	})
	if err != nil {
		t.Fatalf("событие не собрано: %v", err)
	}

	if strings.Contains(string(event.Body), "@") {
		t.Errorf("в событии заказа найден адрес: %s", event.Body)
	}
}
