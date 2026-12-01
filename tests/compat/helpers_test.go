// Package compat_test сверяет новый сервис с прежним Laravel-сервисом.
//
// Проверки читают общий каталог контрактов и исходники прежнего сервиса на
// диске: копий схем и перечней статусов в этом проекте нет. Сверка ловит
// несовместимое изменение до выкладки, а не в работе.
package compat_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// contractsRelative — путь к общим схемам относительно корня модуля.
const contractsRelative = "../courier/contracts/notifications"

// legacyDomainRelative — путь к домену прежнего сервиса относительно корня модуля.
const legacyDomainRelative = "../courier/services/notifications/app/Domain/Notifications"

// moduleRoot находит корень модуля по go.mod.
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

// resolvePath переводит относительный путь в абсолютный от корня модуля.
func resolvePath(t *testing.T, relative string) string {
	t.Helper()

	path := relative
	if !filepath.IsAbs(path) {
		path = filepath.Join(moduleRoot(t), path)
	}

	if _, err := os.Stat(path); err != nil {
		t.Skipf("источник сверки недоступен: %s", path)
	}

	return path
}

// contractsDir возвращает каталог общих схем.
func contractsDir(t *testing.T) string {
	t.Helper()

	return resolvePath(t, contractsRelative)
}

// legacyDomainDir возвращает каталог домена прежнего сервиса.
func legacyDomainDir(t *testing.T) string {
	t.Helper()

	return resolvePath(t, legacyDomainRelative)
}

// contractDocument — разобранная схема события.
type contractDocument struct {
	File          string
	EventType     string
	SchemaVersion string
	Stream        string
	Direction     string
	Envelope      []string
	Payload       []string
}

// readContract читает схему события из общего каталога.
func readContract(t *testing.T, path string) contractDocument {
	t.Helper()

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("схема %s не читается: %v", filepath.Base(path), err)
	}

	var document struct {
		EventType     string   `json:"x-event-type"`
		SchemaVersion string   `json:"x-schema-version"`
		Stream        string   `json:"x-stream"`
		Direction     string   `json:"x-direction"`
		Required      []string `json:"required"`
		Properties    struct {
			Payload struct {
				Required []string `json:"required"`
			} `json:"payload"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(content, &document); err != nil {
		t.Fatalf("схема %s не разбирается: %v", filepath.Base(path), err)
	}

	return contractDocument{
		File:          filepath.Base(path),
		EventType:     document.EventType,
		SchemaVersion: document.SchemaVersion,
		Stream:        document.Stream,
		Direction:     document.Direction,
		Envelope:      document.Required,
		Payload:       document.Properties.Payload.Required,
	}
}

// contractFiles перечисляет файлы схем в устойчивом порядке.
func contractFiles(t *testing.T) []string {
	t.Helper()

	entries, err := os.ReadDir(contractsDir(t))
	if err != nil {
		t.Fatalf("каталог схем не читается: %v", err)
	}

	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		files = append(files, filepath.Join(contractsDir(t), entry.Name()))
	}

	if len(files) == 0 {
		t.Fatal("в каталоге схем нет файлов JSON")
	}

	slices.Sort(files)

	return files
}

// legacyConstants вытаскивает значения констант из PHP-файла enum или класса.
//
// Разбор намеренно простой: сверяется набор строковых значений, а не код.
func legacyConstants(t *testing.T, file string) []string {
	t.Helper()

	path := filepath.Join(legacyDomainDir(t), file)

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("файл прежнего сервиса %s не читается: %v", file, err)
	}

	pattern := regexp.MustCompile(`(?:case\s+\w+\s*=\s*|const\s+\w+\s*=\s*)'([^']+)'`)
	matches := pattern.FindAllStringSubmatch(string(content), -1)

	values := make([]string, 0, len(matches))
	for _, match := range matches {
		values = append(values, match[1])
	}

	if len(values) == 0 {
		t.Fatalf("в файле %s не найдено значений", file)
	}

	slices.Sort(values)

	return values
}

// domainValues перечисляет значения домена нового сервиса.
func domainValues[T ~string](values []T) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, string(value))
	}

	slices.Sort(result)

	return result
}

// equalSets сообщает, что наборы значений совпадают.
func equalSets(left, right []string) bool {
	return slices.Equal(left, right)
}
