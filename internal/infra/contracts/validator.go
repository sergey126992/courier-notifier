package contracts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/sergey126992/courier-notifier/internal/ports"
)

// schemaKeySeparator разделяет тип события и версию конверта в ключе схемы.
const schemaKeySeparator = "@"

// Validator проверяет конверты событий по общим JSON Schema.
//
// Схемы компилируются один раз при создании и далее живут в памяти: каталог
// схем монтируется в сервис только для чтения и не читается на каждом событии.
type Validator struct {
	schemas map[string]*jsonschema.Schema
}

// NewValidator компилирует все схемы каталога и индексирует их по типу
// события и версии конверта.
func NewValidator(dir string) (*Validator, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, errors.New("каталог схем недоступен или не читается")
	}

	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.AssertFormat()

	schemas := make(map[string]*jsonschema.Schema)

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), schemaExtension) {
			continue
		}

		path := filepath.Join(dir, entry.Name())

		// Каталог схем задан окружением, имя файла взято из листинга каталога.
		content, err := os.ReadFile(path) //nolint:gosec // путь собран из каталога схем
		if err != nil {
			return nil, fmt.Errorf("схема %s не читается", entry.Name())
		}

		var header struct {
			EventType string `json:"x-event-type"`
			Version   string `json:"x-schema-version"`
		}
		if unmarshalErr := json.Unmarshal(content, &header); unmarshalErr != nil {
			return nil, fmt.Errorf("схема %s не является JSON", entry.Name())
		}
		if header.EventType == "" || header.Version == "" {
			return nil, fmt.Errorf("схема %s не описывает тип события и версию", entry.Name())
		}

		schema, err := compiler.Compile(path)
		if err != nil {
			return nil, fmt.Errorf("схема %s не компилируется", entry.Name())
		}

		schemas[header.EventType+schemaKeySeparator+header.Version] = schema
	}

	if len(schemas) == 0 {
		return nil, errors.New("в каталоге схем нет файлов JSON Schema")
	}

	return &Validator{schemas: schemas}, nil
}

// Count возвращает число загруженных схем.
func (v *Validator) Count() int {
	return len(v.schemas)
}

// Validate проверяет конверт по схеме выбранного типа и версии.
//
// Неизвестный тип или версия — ErrContractUnknown, нарушение схемы —
// ErrContractInvalid. Текст ошибки называет только тип и версию: значения
// полей события в ошибку не попадают.
func (v *Validator) Validate(ctx context.Context, eventType, schemaVersion string, body []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	schema, ok := v.schemas[eventType+schemaKeySeparator+schemaVersion]
	if !ok {
		return fmt.Errorf("%w: тип %q, версия %q", ports.ErrContractUnknown, eventType, schemaVersion)
	}

	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: тип %q, версия %q: тело не является JSON", ports.ErrContractInvalid, eventType, schemaVersion)
	}

	if err := schema.Validate(instance); err != nil {
		return fmt.Errorf("%w: тип %q, версия %q", ports.ErrContractInvalid, eventType, schemaVersion)
	}

	return nil
}
