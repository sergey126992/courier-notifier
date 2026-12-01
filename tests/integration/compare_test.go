package integration_test

import (
	"context"
	"testing"

	"github.com/sergey126992/courier-notifier/internal/app/compare"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
)

// fixedRows отдаёт заранее заданные строки журнала.
type fixedRows struct {
	rows []compare.Row
}

// Rows возвращает строки подставного журнала.
func (f fixedRows) Rows(context.Context, int) ([]compare.Row, error) {
	return f.rows, nil
}

// TestCompareSourcesOnRealDatabase проверяет чтение журнала и поиск расхождений.
func TestCompareSourcesOnRealDatabase(t *testing.T) {
	pool := requirePool(t)
	truncateAll(t, pool)

	eventID := newUUID(t)
	recipient := domain.RecipientID(nextOrderID())

	insertNotification(t, pool, eventID, recipient, domain.ChannelEmail,
		domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	// Прежний журнал читается из базы, новый — из подставного источника,
	// в котором состояние строки разошлось.
	primary := postgres.NewCompareSource(pool)
	secondary := fixedRows{rows: []compare.Row{{
		NotificationID: 900,
		EventID:        eventID,
		RecipientID:    recipient.Int64(),
		Channel:        domain.ChannelEmail.String(),
		Template:       domain.TemplateOrderCreatedEmail.String(),
		Status:         domain.NotificationStatusFailed.String(),
	}}}

	report, err := compare.Run(testContext(t), compare.Options{Primary: primary, Secondary: secondary})
	if err != nil {
		t.Fatalf("сравнение: %v", err)
	}

	if report.PrimaryRows != 1 || report.SecondaryRows != 1 {
		t.Fatalf("строк прочитано: %d и %d", report.PrimaryRows, report.SecondaryRows)
	}

	status := false
	for _, difference := range report.Differences {
		if difference.Class == compare.ClassStatus {
			status = true
			if difference.PrimaryStatus != "created" || difference.SecondaryStatus != "failed" {
				t.Errorf("статусы = %q и %q", difference.PrimaryStatus, difference.SecondaryStatus)
			}
		}
	}
	if !status {
		t.Fatalf("расхождение статуса не найдено: %+v", report.Differences)
	}

	// Одинаковые журналы расхождений не дают.
	same, err := compare.Run(testContext(t), compare.Options{Primary: primary, Secondary: primary})
	if err != nil {
		t.Fatalf("сравнение одинаковых журналов: %v", err)
	}
	if !same.Matched() {
		t.Fatalf("одинаковые журналы дали расхождения: %+v", same.Differences)
	}
}
