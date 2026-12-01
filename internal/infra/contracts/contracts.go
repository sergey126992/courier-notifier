// Package contracts проверяет читаемость каталога общих JSON Schema.
package contracts

import (
	"context"
	"errors"
	"os"
	"strings"
)

// schemaExtension — расширение файлов схем.
const schemaExtension = ".json"

// Check — проверка каталога схем, смонтированного только для чтения.
type Check struct {
	dir string
}

// NewCheck создаёт проверку для указанного каталога.
func NewCheck(dir string) *Check {
	return &Check{dir: dir}
}

// Name возвращает техническое имя проверки.
func (c *Check) Name() string {
	return "contracts"
}

// Check проверяет, что каталог читается и содержит хотя бы одну схему.
func (c *Check) Check(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return errors.New("каталог схем недоступен или не читается")
	}

	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), schemaExtension) {
			return nil
		}
	}

	return errors.New("в каталоге схем нет файлов JSON Schema")
}
