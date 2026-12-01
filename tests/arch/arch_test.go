// Package arch_test проверяет правило зависимостей между слоями сервиса.
//
// Правило: домен не знает ничего внешнего, сценарии знают домен и порты,
// инфраструктура реализует порты, транспорт вызывает сценарии, cmd собирает
// всё вместе. Нарушение — красный тест, а не договорённость.
package arch_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// modulePrefix — префикс внутренних пакетов модуля.
const modulePrefix = "github.com/sergey126992/courier-notifier/"

// rule описывает запрещённые импорты для каталога слоя.
type rule struct {
	layer     string
	forbidden []string
}

// rules — правила зависимостей по слоям.
var rules = []rule{
	{
		// Домен не знает ни HTTP, ни базы, ни брокера, ни соседних слоёв.
		layer: "internal/domain",
		forbidden: []string{
			"net/http",
			"database/sql",
			"github.com/gin-gonic/",
			"github.com/jackc/pgx",
			"github.com/rabbitmq/",
			modulePrefix + "internal/",
		},
	},
	{
		// Сценарии не знают инфраструктуры и транспорта.
		layer: "internal/app",
		forbidden: []string{
			"github.com/gin-gonic/",
			"github.com/jackc/pgx",
			"github.com/rabbitmq/",
			modulePrefix + "internal/infra",
			modulePrefix + "internal/transport",
			modulePrefix + "internal/worker",
		},
	},
	{
		// Порты не зависят от реализаций.
		layer: "internal/ports",
		forbidden: []string{
			"github.com/gin-gonic/",
			"github.com/jackc/pgx",
			"github.com/rabbitmq/",
			modulePrefix + "internal/app",
			modulePrefix + "internal/infra",
			modulePrefix + "internal/transport",
		},
	},
	{
		// Инфраструктура не знает транспорта.
		layer:     "internal/infra",
		forbidden: []string{modulePrefix + "internal/transport"},
	},
	{
		// Транспорт не обращается к инфраструктуре напрямую.
		layer:     "internal/transport",
		forbidden: []string{modulePrefix + "internal/infra"},
	},
}

// TestLayerDependencies проверяет импорты во всех файлах проекта.
func TestLayerDependencies(t *testing.T) {
	t.Parallel()

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("не удалось определить корень проекта: %v", err)
	}

	violations, err := findViolations(root, rules)
	if err != nil {
		t.Fatalf("не удалось разобрать импорты: %v", err)
	}

	for _, violation := range violations {
		t.Errorf("%s", violation)
	}
}

// TestStructure проверяет наличие каталогов каркаса.
func TestStructure(t *testing.T) {
	t.Parallel()

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("не удалось определить корень проекта: %v", err)
	}

	directories := []string{
		"cmd/notifier",
		"internal/config",
		"internal/domain",
		"internal/app",
		"internal/ports",
		"internal/infra",
		"internal/transport/http",
		"internal/worker",
		"internal/observability",
		"migrations",
		"templates",
		"docs",
		"deploy",
		"tests",
	}

	for _, directory := range directories {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(directory)))
		if err != nil || !info.IsDir() {
			t.Errorf("нет каталога %s", directory)
		}
	}
}

// TestFindViolationsDetectsForbiddenImport проверяет, что проверка работает.
func TestFindViolationsDetectsForbiddenImport(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	file := filepath.Join(root, "internal", "domain", "broken.go")
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatalf("не удалось создать каталог: %v", err)
	}
	content := "package domain\n\nimport _ \"github.com/gin-gonic/gin\"\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatalf("не удалось записать файл: %v", err)
	}

	violations, err := findViolations(root, rules)
	if err != nil {
		t.Fatalf("не удалось разобрать импорты: %v", err)
	}
	if len(violations) != 1 {
		t.Fatalf("нарушений = %d, ожидалось одно: %v", len(violations), violations)
	}
	if !strings.Contains(violations[0], "github.com/gin-gonic/gin") {
		t.Errorf("нарушение не называет импорт: %s", violations[0])
	}
}

// findViolations обходит файлы и собирает нарушения правил.
func findViolations(root string, rules []rule) ([]string, error) {
	violations := make([]string, 0)
	files := token.NewFileSet()

	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}

		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)

		var layer string
		for _, candidate := range rules {
			if strings.HasPrefix(relative, candidate.layer+"/") {
				layer = candidate.layer
				break
			}
		}
		if layer == "" {
			return nil
		}

		parsed, err := parser.ParseFile(files, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}

		for _, imported := range parsed.Imports {
			pathValue, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				return err
			}

			for _, forbidden := range forbiddenFor(layer, rules) {
				if strings.HasPrefix(pathValue, forbidden) {
					violations = append(violations, pathValue+" нельзя импортировать в "+layer+" ("+relative+")")
					break
				}
			}
		}

		return nil
	})

	return violations, err
}

// forbiddenFor возвращает запрещённые импорты слоя.
func forbiddenFor(layer string, rules []rule) []string {
	for _, candidate := range rules {
		if candidate.layer == layer {
			return candidate.forbidden
		}
	}
	return nil
}
