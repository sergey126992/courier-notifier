package compare_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/compare"
)

// fakeSource отдаёт заранее заданные строки журнала.
type fakeSource struct {
	rows []compare.Row
	err  error
}

// Rows возвращает строки журнала подставной базы.
func (s fakeSource) Rows(context.Context, int) ([]compare.Row, error) {
	return s.rows, s.err
}

// row собирает строку журнала для проверки.
func row(id int64, eventID string, recipient int64, channel, template, status string) compare.Row {
	return compare.Row{
		NotificationID: id,
		EventID:        eventID,
		RecipientID:    recipient,
		Channel:        channel,
		Template:       template,
		Status:         status,
	}
}

// fixedTime — момент сравнения в проверках.
var fixedTime = time.Date(2026, time.November, 22, 12, 0, 0, 0, time.UTC)

// runCompare сравнивает два набора строк.
func runCompare(t *testing.T, primary, secondary []compare.Row) compare.Report {
	t.Helper()

	report, err := compare.Run(context.Background(), compare.Options{
		Primary:   fakeSource{rows: primary},
		Secondary: fakeSource{rows: secondary},
		Now:       func() time.Time { return fixedTime },
	})
	if err != nil {
		t.Fatalf("сравнение: %v", err)
	}

	return report
}

// requireClass проверяет наличие расхождения указанного класса.
func requireClass(t *testing.T, report compare.Report, class compare.Class) compare.Difference {
	t.Helper()

	for _, difference := range report.Differences {
		if difference.Class == class {
			return difference
		}
	}

	t.Fatalf("расхождение класса %q не найдено: %+v", class, report.Differences)

	return compare.Difference{}
}

func TestCompareFindsEveryClass(t *testing.T) {
	t.Parallel()

	const eventID = "4f9c4a2e-6b1d-4a3f-9c1e-2b3d4e5f6a7b"

	primary := []compare.Row{
		// Совпадающая строка.
		row(1, eventID, 10, "email", "order_created_email", "sent"),
		// Только в прежнем журнале: новый сервис строку не создал.
		row(2, eventID, 11, "email", "order_created_email", "sent"),
		// Расхождение политики: у получателя есть канал push, но нет email.
		row(3, eventID, 12, "email", "order_created_email", "sent"),
		// Расхождение шаблона.
		row(4, eventID, 13, "email", "order_created_email", "sent"),
		// Расхождение статуса.
		row(5, eventID, 14, "email", "order_created_email", "sent"),
		// Дедупликация: две строки одного ключа в прежнем журнале.
		row(6, eventID, 15, "email", "order_created_email", "sent"),
		row(7, eventID, 15, "email", "order_created_email", "sent"),
	}

	secondary := []compare.Row{
		row(101, eventID, 10, "email", "order_created_email", "sent"),
		row(102, eventID, 12, "push", "order_created_push", "sent"),
		row(103, eventID, 13, "email", "order_delivered_email", "sent"),
		row(104, eventID, 14, "email", "order_created_email", "failed"),
		row(105, eventID, 15, "email", "order_created_email", "sent"),
		// Строка только в новом журнале.
		row(106, eventID, 16, "email", "order_created_email", "sent"),
	}

	report := runCompare(t, primary, secondary)

	if report.Matched() {
		t.Fatal("расхождения не найдены")
	}
	if report.PrimaryRows != len(primary) || report.SecondaryRows != len(secondary) {
		t.Errorf("строк прочитано: %d и %d", report.PrimaryRows, report.SecondaryRows)
	}

	missing := requireClass(t, report, compare.ClassMissing)
	if missing.Key.RecipientID != 11 {
		t.Errorf("отсутствующая строка получателя = %d", missing.Key.RecipientID)
	}

	policy := requireClass(t, report, compare.ClassPolicy)
	if policy.Key.RecipientID != 12 {
		t.Errorf("расхождение политики у получателя = %d", policy.Key.RecipientID)
	}

	templateDiff := requireClass(t, report, compare.ClassTemplate)
	if templateDiff.SecondaryTemplate != "order_delivered_email" {
		t.Errorf("шаблон нового сервиса = %q", templateDiff.SecondaryTemplate)
	}

	statusDiff := requireClass(t, report, compare.ClassStatus)
	if statusDiff.PrimaryStatus != "sent" || statusDiff.SecondaryStatus != "failed" {
		t.Errorf("статусы = %q и %q", statusDiff.PrimaryStatus, statusDiff.SecondaryStatus)
	}

	dedupDiff := requireClass(t, report, compare.ClassDedup)
	if dedupDiff.Key.RecipientID != 15 {
		t.Errorf("дедупликация у получателя = %d", dedupDiff.Key.RecipientID)
	}

	// Лишняя строка нового журнала — канал push получателя 12: у прежнего
	// сервиса по этому ключу строки нет, расхождение политики учтено отдельно.
	unexpected := requireClass(t, report, compare.ClassUnexpected)
	if unexpected.Key.RecipientID != 12 || unexpected.Key.Channel != "push" {
		t.Errorf("лишняя строка = %+v", unexpected.Key)
	}

	for _, class := range compare.Classes() {
		if report.Summary[class] == 0 {
			t.Errorf("класс %q не найден", class)
		}
	}
}

func TestCompareMatchedJournals(t *testing.T) {
	t.Parallel()

	const eventID = "4f9c4a2e-6b1d-4a3f-9c1e-2b3d4e5f6a7b"

	primary := []compare.Row{row(1, eventID, 10, "email", "order_created_email", "sent")}
	secondary := []compare.Row{row(101, eventID, 10, "email", "order_created_email", "sent")}

	report := runCompare(t, primary, secondary)
	if !report.Matched() {
		t.Fatalf("журналы совпадают, найдено: %+v", report.Differences)
	}
}

func TestCompareReportsHaveNoPersonalData(t *testing.T) {
	t.Parallel()

	const eventID = "4f9c4a2e-6b1d-4a3f-9c1e-2b3d4e5f6a7b"

	report := runCompare(t,
		[]compare.Row{row(1, eventID, 10, "email", "order_created_email", "sent")},
		nil,
	)

	var text bytes.Buffer
	if err := compare.WriteText(&text, report); err != nil {
		t.Fatalf("текстовый отчёт: %v", err)
	}

	var document bytes.Buffer
	if err := compare.WriteJSON(&document, report); err != nil {
		t.Fatalf("машинный отчёт: %v", err)
	}

	for name, output := range map[string]string{"текст": text.String(), "json": document.String()} {
		if output == "" {
			t.Fatalf("%s: отчёт пуст", name)
		}
		for _, forbidden := range []string{"@", "+7", "chat_id", "token"} {
			if strings.Contains(strings.ToLower(output), forbidden) {
				t.Errorf("%s: в отчёте найдено %q:\n%s", name, forbidden, output)
			}
		}
	}

	// Машинный отчёт разбирается и содержит ключ сравнения.
	var parsed struct {
		Matched     bool `json:"matched"`
		Differences []struct {
			Class     string `json:"class"`
			EventID   string `json:"event_id"`
			Recipient int64  `json:"recipient_id"`
			Channel   string `json:"channel"`
		} `json:"differences"`
		Summary map[string]int `json:"summary"`
	}
	if err := json.Unmarshal(document.Bytes(), &parsed); err != nil {
		t.Fatalf("машинный отчёт не разбирается: %v", err)
	}
	if parsed.Matched || len(parsed.Differences) != 1 {
		t.Fatalf("машинный отчёт: %+v", parsed)
	}
	if parsed.Differences[0].EventID != eventID || parsed.Differences[0].Recipient != 10 {
		t.Errorf("ключ расхождения = %+v", parsed.Differences[0])
	}
	if parsed.Summary[string(compare.ClassMissing)] != 1 {
		t.Errorf("сводка = %v", parsed.Summary)
	}
}

func TestCompareRequiresSources(t *testing.T) {
	t.Parallel()

	if _, err := compare.Run(context.Background(), compare.Options{}); err == nil {
		t.Fatal("без источников сравнение должно отклоняться")
	}

	if _, err := compare.Run(context.Background(), compare.Options{
		Primary:   fakeSource{err: errSource},
		Secondary: fakeSource{},
	}); err == nil {
		t.Fatal("сбой источника должен возвращать ошибку")
	}
}

// errSource — сбой подставного источника.
var errSource = errorText("источник недоступен")

// errorText — простая ошибка проверки.
type errorText string

// Error возвращает текст ошибки.
func (e errorText) Error() string { return string(e) }
