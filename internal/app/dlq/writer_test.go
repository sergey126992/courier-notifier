package dlq_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/dlq"
	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// fakeEntries запоминает записи очереди разбора.
type fakeEntries struct {
	opened   []ports.DlqRecord
	resolved []domain.NotificationID
}

func (f *fakeEntries) ListPage(context.Context, ports.Querier, ports.DlqPageFilter) ([]ports.DlqRecord, error) {
	return nil, errors.New("операция не используется")
}

func (f *fakeEntries) Insert(context.Context, ports.Querier, ports.DlqRecord) (ports.DlqRecord, error) {
	return ports.DlqRecord{}, nil
}

func (f *fakeEntries) SetState(context.Context, ports.Querier, domain.NotificationID, domain.Channel, domain.DlqState, *time.Time) error {
	return nil
}

func (f *fakeEntries) UpsertOpen(_ context.Context, _ ports.Querier, record ports.DlqRecord) (ports.DlqRecord, error) {
	f.opened = append(f.opened, record)
	return record, nil
}

func (f *fakeEntries) Resolve(_ context.Context, _ ports.Querier, notificationID domain.NotificationID, _ domain.Channel, _ time.Time) error {
	f.resolved = append(f.resolved, notificationID)
	return nil
}

func (f *fakeEntries) FindByID(context.Context, ports.Querier, int64) (ports.DlqRecord, error) {
	return ports.DlqRecord{}, ports.ErrNotFound
}

func (f *fakeEntries) MarkReplayed(context.Context, ports.Querier, int64, time.Time) (ports.DlqRecord, error) {
	return ports.DlqRecord{}, nil
}

func (f *fakeEntries) PurgeResolved(context.Context, ports.Querier, time.Time) (int64, error) {
	return 0, nil
}

// finalNotification собирает строку журнала заданного канала.
func finalNotification(t *testing.T, channel domain.Channel, template domain.Template) domain.Notification {
	t.Helper()

	notification, err := domain.NewNotification(domain.NotificationInput{
		EventID:      domain.EventID("4f9c4a2e-6b1d-4a3f-9c1e-2b3d4e5f6a7b"),
		EventType:    template.EventType(),
		OrderID:      domain.OrderID("101"),
		TrackingCode: domain.TrackingCode("TRK-101"),
		RecipientID:  domain.RecipientID(10),
		Role:         domain.RecipientRoleSender,
		Channel:      channel,
		Template:     template,
	})
	if err != nil {
		t.Fatalf("не удалось создать уведомление: %v", err)
	}
	return notification
}

func TestWriterRecordsFailure(t *testing.T) {
	t.Parallel()

	entries := &fakeEntries{}
	writer := dlq.NewWriter(entries)
	now := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)

	notification := finalNotification(t, domain.ChannelPush, domain.TemplateOrderAssignedPush)
	err := writer.Record(context.Background(), nil, sending.AttemptResult{
		Notification: notification,
		Status:       domain.NotificationStatusFailed,
		Attempt:      2,
		Class:        domain.AttemptClassBusiness,
		Code:         domain.ErrorCodePushProviderRejected,
		At:           now,
	})
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(entries.opened) != 1 || entries.opened[0].Channel != domain.ChannelPush {
		t.Fatalf("записи очереди = %+v", entries.opened)
	}
	if entries.opened[0].ErrorCode == nil || *entries.opened[0].ErrorCode != domain.ErrorCodePushProviderRejected.String() {
		t.Errorf("код причины = %v", entries.opened[0].ErrorCode)
	}
}

func TestWriterSkipsPushTokenMissing(t *testing.T) {
	t.Parallel()

	entries := &fakeEntries{}
	writer := dlq.NewWriter(entries)
	now := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)

	notification := finalNotification(t, domain.ChannelPush, domain.TemplateOrderAssignedPush)
	err := writer.Record(context.Background(), nil, sending.AttemptResult{
		Notification: notification,
		Status:       domain.NotificationStatusFailed,
		Attempt:      1,
		Class:        domain.AttemptClassBusiness,
		Code:         domain.ErrorCodePushTokenMissing,
		At:           now,
	})
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(entries.opened) != 0 {
		t.Fatalf("отсутствие токена не должно создавать запись очереди: %+v", entries.opened)
	}
}

func TestWriterResolvesSent(t *testing.T) {
	t.Parallel()

	entries := &fakeEntries{}
	writer := dlq.NewWriter(entries)
	now := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)

	notification := finalNotification(t, domain.ChannelEmail, domain.TemplateOrderCreatedEmail)
	err := writer.Record(context.Background(), nil, sending.AttemptResult{
		Notification: notification,
		Status:       domain.NotificationStatusSent,
		Attempt:      1,
		At:           now,
	})
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(entries.resolved) != 1 {
		t.Fatalf("успех должен закрывать запись канала: %v", entries.resolved)
	}
	if len(entries.opened) != 0 {
		t.Errorf("успех не должен создавать запись отказа: %+v", entries.opened)
	}
}
