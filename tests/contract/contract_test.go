// Package contract_test проверяет общие схемы событий и примеры каждого типа.
//
// Каталог схем — единственный экземпляр, он живёт в проекте `courier` и
// смонтирован в сервис только для чтения. Копий схем в этом проекте нет:
// контрактный тест читает их по пути из NOTIFIER_CONTRACTS_DIR и проверяет,
// что схемы компилируются как JSON Schema draft 2020-12, а примеры событий
// каждого `event_type` проходят валидацию.
package contract_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// defaultContractsDir — путь к общим схемам относительно корня модуля.
const defaultContractsDir = "../courier/contracts/notifications"

// draft2020 — адрес метасхемы, с которой работают контракты сервиса.
const draft2020 = "https://json-schema.org/draft/2020-12/schema"

// moduleRoot находит корень модуля по go.mod: относительные пути из
// NOTIFIER_CONTRACTS_DIR отсчитываются от него, а не от каталога пакета.
func moduleRoot(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("рабочий каталог не определён: %v", err)
	}

	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("корень модуля с go.mod не найден")
		}
		dir = parent
	}
}

// contractsDir возвращает каталог схем или останавливает тест понятной причиной.
//
// Без каталога схем проверка смысла не имеет: локально тест пропускается,
// а в CI (CI=true) или при NOTIFIER_CONTRACTS_REQUIRED=1 падает, чтобы
// отсутствие контрактов не осталось незамеченным.
func contractsDir(t *testing.T) string {
	t.Helper()

	dir := os.Getenv("NOTIFIER_CONTRACTS_DIR")
	if dir == "" {
		dir = defaultContractsDir
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(moduleRoot(t), dir)
	}

	info, err := os.Stat(dir)
	if err == nil && info.IsDir() {
		return dir
	}

	message := "каталог общих схем не найден: " + dir

	required := os.Getenv("NOTIFIER_CONTRACTS_REQUIRED") == "1" || strings.EqualFold(os.Getenv("CI"), "true")
	if required {
		t.Fatalf("%s: контрактная проверка обязательна, задайте NOTIFIER_CONTRACTS_DIR", message)
	}
	if testing.Short() {
		t.Skipf("%s: контрактная проверка пропущена в коротком режиме", message)
	}

	t.Skipf("%s: задайте NOTIFIER_CONTRACTS_DIR с каталогом общих схем", message)

	return ""
}

// schemaFiles возвращает файлы схем в устойчивом порядке.
func schemaFiles(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("каталог схем не читается: %v", err)
	}

	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		files = append(files, filepath.Join(dir, entry.Name()))
	}

	if len(files) == 0 {
		t.Fatal("в каталоге схем нет файлов JSON")
	}

	slices.Sort(files)

	return files
}

// readDocument читает схему как обычный JSON-объект.
func readDocument(t *testing.T, path string) map[string]any {
	t.Helper()

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("схема %s не читается: %v", filepath.Base(path), err)
	}

	var document map[string]any
	if err := json.Unmarshal(content, &document); err != nil {
		t.Fatalf("схема %s не является JSON: %v", filepath.Base(path), err)
	}

	return document
}

// TestSchemasCompileAsDraft2020 проверяет, что все схемы — draft 2020-12 и компилируются.
func TestSchemasCompileAsDraft2020(t *testing.T) {
	t.Parallel()

	dir := contractsDir(t)

	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.AssertFormat()

	for _, path := range schemaFiles(t, dir) {
		name := filepath.Base(path)

		document := readDocument(t, path)
		if draft, _ := document["$schema"].(string); draft != draft2020 {
			t.Errorf("схема %s объявляет $schema=%q, ожидалась draft 2020-12", name, draft)
		}

		if _, err := compiler.Compile(path); err != nil {
			t.Errorf("схема %s не компилируется: %v", name, err)
		}
	}
}

// TestExamplesMatchSchemas проверяет примеры событий по схемам каждого event_type.
func TestExamplesMatchSchemas(t *testing.T) {
	t.Parallel()

	dir := contractsDir(t)

	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.AssertFormat()

	examples := eventExamples()
	schemas := make(map[string]*jsonschema.Schema, len(examples))

	for _, path := range schemaFiles(t, dir) {
		document := readDocument(t, path)
		eventType, _ := document["x-event-type"].(string)
		if eventType == "" {
			t.Errorf("схема %s не объявляет x-event-type", filepath.Base(path))
			continue
		}

		schema, err := compiler.Compile(path)
		if err != nil {
			t.Errorf("схема %s не компилируется: %v", filepath.Base(path), err)
			continue
		}

		if _, exists := schemas[eventType]; exists {
			t.Errorf("event_type %q описан дважды", eventType)
		}
		schemas[eventType] = schema
	}

	for eventType, raw := range examples {
		schema, ok := schemas[eventType]
		if !ok {
			t.Errorf("для примера event_type=%q нет схемы", eventType)
			continue
		}

		instance, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
		if err != nil {
			t.Errorf("пример %q не является JSON: %v", eventType, err)
			continue
		}

		if err := schema.Validate(instance); err != nil {
			t.Errorf("пример %q не проходит валидацию: %v", eventType, err)
		}
	}

	for eventType := range schemas {
		if _, ok := examples[eventType]; !ok {
			t.Errorf("для схемы event_type=%q нет примера", eventType)
		}
	}
}

// eventExamples — по одному примеру события на каждый event_type контрактов.
//
// Примеры живут в тесте, а не в каталоге схем: схемы — единственный экземпляр
// контракта, примеры — часть проверки. Персональные данные в примере
// user.contact_changed вымышлены.
func eventExamples() map[string]string {
	return map[string]string{
		"order.created": `{
			"message_id": "8f14e45f-ceea-467f-a1b1-3f2a1f6b8b11",
			"event_type": "order.created",
			"schema_version": "v1",
			"correlation_id": "req-0123456789abcdef",
			"occurred_at": "2026-11-22T10:00:00+03:00",
			"aggregate_type": "order",
			"aggregate_id": 42,
			"payload": {
				"event_id": "3fa85f64-5717-4562-b3fc-2c963f66afa6",
				"order_id": 42,
				"tracking_code": "KRG-2026-000042",
				"sender_id": 7,
				"status": "created",
				"occurred_at": "2026-11-22T10:00:00+03:00",
				"locale": "ru",
				"pickup_district": "Центральный",
				"transport": "foot",
				"price_amount": 49000,
				"price_currency": "RUB"
			}
		}`,
		"order.assigned": `{
			"message_id": "8f14e45f-ceea-467f-a1b1-3f2a1f6b8b12",
			"event_type": "order.assigned",
			"schema_version": "v1",
			"correlation_id": "req-0123456789abcdef",
			"occurred_at": "2026-11-22T10:05:00+03:00",
			"aggregate_type": "order",
			"aggregate_id": 42,
			"payload": {
				"event_id": "3fa85f64-5717-4562-b3fc-2c963f66afa7",
				"order_id": 42,
				"tracking_code": "KRG-2026-000042",
				"sender_id": 7,
				"status": "assigned",
				"occurred_at": "2026-11-22T10:05:00+03:00",
				"locale": "ru",
				"courier_id": 15,
				"assignment_id": 900,
				"assigned_at": "2026-11-22T10:05:00+03:00"
			}
		}`,
		"order.picked_up": `{
			"message_id": "8f14e45f-ceea-467f-a1b1-3f2a1f6b8b13",
			"event_type": "order.picked_up",
			"schema_version": "v1",
			"occurred_at": "2026-11-22T10:20:00+03:00",
			"aggregate_type": "order",
			"aggregate_id": 42,
			"payload": {
				"event_id": "3fa85f64-5717-4562-b3fc-2c963f66afa8",
				"order_id": 42,
				"tracking_code": "KRG-2026-000042",
				"sender_id": 7,
				"status": "picked_up",
				"occurred_at": "2026-11-22T10:20:00+03:00",
				"locale": "ru",
				"courier_id": 15,
				"assignment_id": 900,
				"picked_up_at": "2026-11-22T10:20:00+03:00"
			}
		}`,
		"order.delivered": `{
			"message_id": "8f14e45f-ceea-467f-a1b1-3f2a1f6b8b14",
			"event_type": "order.delivered",
			"schema_version": "v1",
			"occurred_at": "2026-11-22T11:00:00+03:00",
			"aggregate_type": "order",
			"aggregate_id": 42,
			"payload": {
				"event_id": "3fa85f64-5717-4562-b3fc-2c963f66afa9",
				"order_id": 42,
				"tracking_code": "KRG-2026-000042",
				"sender_id": 7,
				"status": "delivered",
				"occurred_at": "2026-11-22T11:00:00+03:00",
				"locale": "ru",
				"courier_id": 15,
				"assignment_id": 900,
				"delivered_at": "2026-11-22T11:00:00+03:00"
			}
		}`,
		"order.failed": `{
			"message_id": "8f14e45f-ceea-467f-a1b1-3f2a1f6b8b15",
			"event_type": "order.failed",
			"schema_version": "v1",
			"occurred_at": "2026-11-22T11:10:00+03:00",
			"aggregate_type": "order",
			"aggregate_id": 42,
			"payload": {
				"event_id": "3fa85f64-5717-4562-b3fc-2c963f66afaa",
				"order_id": 42,
				"tracking_code": "KRG-2026-000042",
				"sender_id": 7,
				"status": "failed",
				"occurred_at": "2026-11-22T11:10:00+03:00",
				"locale": "ru",
				"courier_id": 15,
				"assignment_id": 900,
				"failure_reason": "recipient_unavailable",
				"failed_at": "2026-11-22T11:10:00+03:00"
			}
		}`,
		"user.contact_changed": `{
			"message_id": "8f14e45f-ceea-467f-a1b1-3f2a1f6b8b16",
			"event_type": "user.contact_changed",
			"schema_version": "v1",
			"occurred_at": "2026-11-22T12:00:00+03:00",
			"aggregate_type": "user",
			"aggregate_id": 7,
			"payload": {
				"event_id": "3fa85f64-5717-4562-b3fc-2c963f66afab",
				"user_id": 7,
				"email": "user@example.com",
				"locale": "ru",
				"occurred_at": "2026-11-22T12:00:00+03:00"
			}
		}`,
		"notification.sent": `{
			"message_id": "8f14e45f-ceea-467f-a1b1-3f2a1f6b8b17",
			"event_type": "notification.sent",
			"schema_version": "v1",
			"occurred_at": "2026-11-22T12:05:00+03:00",
			"aggregate_type": "notification",
			"aggregate_id": 501,
			"payload": {
				"event_id": "3fa85f64-5717-4562-b3fc-2c963f66afac",
				"notification_id": 501,
				"order_id": 42,
				"recipient_id": 7,
				"channel": "email",
				"status": "sent",
				"attempt": 1,
				"occurred_at": "2026-11-22T12:05:00+03:00",
				"correlation_id": "req-0123456789abcdef"
			}
		}`,
		"notification.failed": `{
			"message_id": "8f14e45f-ceea-467f-a1b1-3f2a1f6b8b18",
			"event_type": "notification.failed",
			"schema_version": "v1",
			"occurred_at": "2026-11-22T12:10:00+03:00",
			"aggregate_type": "notification",
			"aggregate_id": 501,
			"payload": {
				"event_id": "3fa85f64-5717-4562-b3fc-2c963f66afad",
				"notification_id": 501,
				"order_id": 42,
				"recipient_id": 7,
				"channel": "email",
				"status": "failed",
				"attempt": 5,
				"occurred_at": "2026-11-22T12:10:00+03:00",
				"correlation_id": "req-0123456789abcdef",
				"error_code": "SMTP_TIMEOUT"
			}
		}`,
	}
}
