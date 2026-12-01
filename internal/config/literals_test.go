package config_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// forbiddenTopologyLiterals — имена элементов топологии, которые могут жить
// только в слое конфигурации. Литерал в коде сломал бы смену имён через окружение.
var forbiddenTopologyLiterals = []string{
	`"events"`,
	`"events.dlx"`,
	`"events.orders"`,
	`"events.contacts"`,
	`"notifications.dlq"`,
}

// TestTopologyNamesLiveInConfigOnly проверяет, что имена обмена и очередей
// не встречаются в исходниках вне слоя конфигурации.
func TestTopologyNamesLiveInConfigOnly(t *testing.T) {
	t.Parallel()

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("не удалось определить корень модуля: %v", err)
	}

	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		relative, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		relative = filepath.ToSlash(relative)
		if strings.HasPrefix(relative, "internal/config/") {
			return nil
		}

		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}

		for _, literal := range forbiddenTopologyLiterals {
			if strings.Contains(string(content), literal) {
				t.Errorf("%s: имя %s должно задаваться только настройками", relative, literal)
			}
		}

		return nil
	})
	if err != nil {
		t.Fatalf("не удалось обойти исходники: %v", err)
	}
}
