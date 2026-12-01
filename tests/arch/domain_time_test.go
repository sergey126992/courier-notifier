package arch_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDomainDoesNotUseSystemTime проверяет, что домен не читает системные часы.
//
// Время приходит в домен через порт Clock, поэтому вызов системного
// времени в пакете домена — нарушение правила зависимостей.
func TestDomainDoesNotUseSystemTime(t *testing.T) {
	t.Parallel()

	root, err := filepath.Abs(filepath.Join("..", "..", "internal", "domain"))
	if err != nil {
		t.Fatalf("не удалось определить каталог домена: %v", err)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("не удалось прочитать каталог домена: %v", err)
	}

	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".go" {
			continue
		}

		path := filepath.Join(root, entry.Name())
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("не удалось прочитать %s: %v", path, err)
		}

		if strings.Contains(string(content), "time.Now(") {
			t.Errorf("в домене запрещён вызов системного времени: %s", entry.Name())
		}
	}
}
