package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/compare"
)

// sampleReport собирает отчёт с расхождением для проверки сохранения.
func sampleReport() compare.Report {
	return compare.Report{
		GeneratedAt:   time.Date(2026, time.November, 22, 12, 0, 0, 0, time.UTC),
		PrimaryRows:   1,
		SecondaryRows: 0,
		Limit:         100,
		Summary:       map[compare.Class]int{compare.ClassMissing: 1},
		Differences: []compare.Difference{{
			Class:           compare.ClassMissing,
			Key:             compare.Key{EventID: "4f9c4a2e-6b1d-4a3f-9c1e-2b3d4e5f6a7b", RecipientID: 55, Channel: "email"},
			PrimaryID:       11,
			PrimaryStatus:   "sent",
			PrimaryTemplate: "order_created_email",
			Detail:          "строка отсутствует в новом журнале",
		}},
	}
}

// TestWriteReportSavesFile проверяет сохранение отчёта в файл.
func TestWriteReportSavesFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "compare.txt")

	var stdout bytes.Buffer
	if err := writeReport(&stdout, path, sampleReport(), false); err != nil {
		t.Fatalf("отчёт не сохранён: %v", err)
	}

	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("файл отчёта не читается: %v", err)
	}
	if string(saved) != stdout.String() {
		t.Error("файл и поток разошлись")
	}
	if !strings.Contains(string(saved), "missing") {
		t.Errorf("в отчёте нет класса расхождения:\n%s", saved)
	}

	// В отчёте нет адресов и телефонов.
	for _, forbidden := range []string{"@", "+7", "chat_id"} {
		if strings.Contains(string(saved), forbidden) {
			t.Errorf("в отчёте найдено %q:\n%s", forbidden, saved)
		}
	}
}

// TestWriteReportJSON проверяет машинно-читаемый отчёт в файле.
func TestWriteReportJSON(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "compare.json")

	var stdout bytes.Buffer
	if err := writeReport(&stdout, path, sampleReport(), true); err != nil {
		t.Fatalf("отчёт не сохранён: %v", err)
	}

	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("файл отчёта не читается: %v", err)
	}
	if !strings.Contains(string(saved), `"matched": false`) {
		t.Errorf("машинный отчёт не содержит итога:\n%s", saved)
	}
}
