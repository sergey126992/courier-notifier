package contracts_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sergey126992/courier-notifier/internal/infra/contracts"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// defaultSchemasDir — общие схемы относительно пакета проверки.
const defaultSchemasDir = "../../../../courier/contracts/notifications"

// schemasDir находит каталог общих схем или останавливает проверку.
func schemasDir(t *testing.T) string {
	t.Helper()

	dir := os.Getenv("NOTIFIER_CONTRACTS_DIR")
	if dir == "" {
		dir = defaultSchemasDir
	}

	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Skipf("каталог общих схем не найден: %s", filepath.Clean(dir))
	}

	return dir
}

const validEnvelope = `{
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
		"locale": "ru"
	}
}`

func newValidator(t *testing.T) *contracts.Validator {
	t.Helper()

	validator, err := contracts.NewValidator(schemasDir(t))
	if err != nil {
		t.Fatalf("схемы не скомпилированы: %v", err)
	}
	return validator
}

func TestValidateAcceptsEnvelope(t *testing.T) {
	t.Parallel()

	validator := newValidator(t)
	if validator.Count() < 8 {
		t.Fatalf("загружено схем = %d, ожидалось не меньше восьми", validator.Count())
	}

	if err := validator.Validate(context.Background(), "order.created", "v1", []byte(validEnvelope)); err != nil {
		t.Fatalf("валидный конверт отклонён: %v", err)
	}
}

func TestValidateRejectsInvalidEnvelope(t *testing.T) {
	t.Parallel()

	validator := newValidator(t)

	broken := strings.Replace(validEnvelope, `"order_id": 42`, `"order_id": "сорок два"`, 1)

	err := validator.Validate(context.Background(), "order.created", "v1", []byte(broken))
	if !errors.Is(err, ports.ErrContractInvalid) {
		t.Fatalf("ожидалась ErrContractInvalid, получено: %v", err)
	}
	if strings.Contains(err.Error(), "order_id") {
		t.Errorf("ошибка называет поле события: %v", err)
	}
}

func TestValidateRejectsUnknownVersionAndType(t *testing.T) {
	t.Parallel()

	validator := newValidator(t)

	for _, testCase := range []struct{ eventType, version string }{
		{"order.created", "v2"},
		{"order.unknown", "v1"},
	} {
		err := validator.Validate(context.Background(), testCase.eventType, testCase.version, []byte(validEnvelope))
		if !errors.Is(err, ports.ErrContractUnknown) {
			t.Errorf("%s/%s: ожидалась ErrContractUnknown, получено: %v", testCase.eventType, testCase.version, err)
		}
	}
}

func TestNewValidatorRejectsEmptyDirectory(t *testing.T) {
	t.Parallel()

	if _, err := contracts.NewValidator(t.TempDir()); err == nil {
		t.Fatal("пустой каталог схем должен считаться ошибкой")
	}
	if _, err := contracts.NewValidator(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Fatal("отсутствующий каталог схем должен считаться ошибкой")
	}
}
