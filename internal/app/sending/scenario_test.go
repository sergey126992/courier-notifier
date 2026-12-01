package sending_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
	"github.com/sergey126992/courier-notifier/templates"
)

// fakeClock — детерминированные часы.
type fakeClock struct{ at time.Time }

func (c fakeClock) Now() time.Time { return c.at }

// stubNotifications — подставной журнал уведомлений.
type stubNotifications struct {
	ports.NotificationRepository
	items   map[domain.NotificationID]domain.Notification
	claim   []domain.Notification
	saved   []domain.Notification
	saveErr error
}

func (s *stubNotifications) FindByID(_ context.Context, _ ports.Querier, id domain.NotificationID) (domain.Notification, error) {
	notification, ok := s.items[id]
	if !ok {
		return domain.Notification{}, fmt.Errorf("%w: уведомление %d", ports.ErrNotFound, id)
	}
	return notification, nil
}

func (s *stubNotifications) Save(_ context.Context, _ ports.Querier, notification domain.Notification, _ domain.NotificationStatus) (domain.Notification, error) {
	if s.saveErr != nil {
		return domain.Notification{}, s.saveErr
	}
	s.saved = append(s.saved, notification)
	s.items[notification.ID] = notification
	return notification, nil
}

func (s *stubNotifications) ClaimReady(context.Context, int) ([]domain.Notification, error) {
	return s.claim, nil
}

// stubAttempts — подставная история попыток.
type stubAttempts struct {
	ports.AttemptRepository
	inserted []ports.AttemptRecord
}

func (s *stubAttempts) Insert(_ context.Context, _ ports.Querier, record ports.AttemptRecord) (ports.AttemptRecord, error) {
	s.inserted = append(s.inserted, record)
	return record, nil
}

// stubTx — транзакция без базы.
type stubTx struct{ ports.Tx }

func (stubTx) Commit(context.Context) error   { return nil }
func (stubTx) Rollback(context.Context) error { return nil }

// stubBeginner открывает подставную транзакцию.
type stubBeginner struct{ err error }

func (b stubBeginner) BeginTx(context.Context) (ports.Tx, error) {
	if b.err != nil {
		return nil, b.err
	}
	return stubTx{}, nil
}

// stubSender — подставной канал отправки.
type stubSender struct {
	err   error
	panic bool
	calls int
}

func (s *stubSender) Send(_ context.Context, _ ports.ChannelMessage, text ports.TextProvider) error {
	s.calls++
	if s.panic {
		panic("сбой канала")
	}
	if _, err := text(domain.LocaleRU); err != nil {
		return err
	}
	return s.err
}

// newScenario собирает сценарий на подставных зависимостях.
func newScenario(notifications ports.NotificationRepository, attempts *stubAttempts, sender ports.ChannelSender, clock fakeClock) *sending.Scenario {
	backoff, err := domain.NewBackoff([]time.Duration{10 * time.Second}, 3, 0, nil)
	if err != nil {
		panic(err)
	}

	return sending.NewScenario(sending.Options{
		Transactions:  stubBeginner{},
		Notifications: notifications,
		Attempts:      attempts,
		Senders:       map[domain.Channel]ports.ChannelSender{domain.ChannelEmail: sender},
		Texts:         sending.NewTexts(templates.FS, "https://example.test/t/{tracking_code}"),
		Backoff:       backoff,
		Clock:         clock,
		MessageLimit:  120,
	})
}

// testNotification собирает строку журнала для проверки.
func testNotification(t *testing.T, id int64, channel domain.Channel, templateName domain.Template) domain.Notification {
	t.Helper()

	notification, err := domain.NewNotification(domain.NotificationInput{
		EventID:      domain.EventID("11111111-1111-4111-8111-111111111111"),
		EventType:    templateName.EventType(),
		OrderID:      domain.OrderID("42"),
		TrackingCode: domain.TrackingCode("KRG-42"),
		RecipientID:  domain.RecipientID(7),
		Role:         domain.RecipientRoleSender,
		Channel:      channel,
		Template:     templateName,
	})
	if err != nil {
		t.Fatalf("уведомление не создано: %v", err)
	}
	notification.ID = domain.NotificationID(id)

	return notification
}

func TestSendSuccessMarksSentAndRecordsAttempt(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	notification := testNotification(t, 1, domain.ChannelEmail, domain.TemplateOrderCreatedEmail)

	notifications := &stubNotifications{items: map[domain.NotificationID]domain.Notification{1: notification}}
	attempts := &stubAttempts{}
	sender := &stubSender{}

	status, err := newScenario(notifications, attempts, sender, fakeClock{now}).Send(context.Background(), 1)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if status != domain.NotificationStatusSent {
		t.Errorf("статус = %s", status)
	}
	if sender.calls != 1 {
		t.Errorf("вызовов канала = %d", sender.calls)
	}
	if len(attempts.inserted) != 1 {
		t.Fatalf("попыток записано = %d", len(attempts.inserted))
	}
	record := attempts.inserted[0]
	if record.Status != ports.AttemptStatusSent || record.Attempt.Number != 1 || !record.Attempt.At.Equal(now) {
		t.Errorf("запись попытки = %+v", record.Status)
	}
	saved := notifications.items[1]
	if saved.Status != domain.NotificationStatusSent || saved.SentAt == nil {
		t.Errorf("строка журнала не переведена в sent")
	}
}

func TestSendBusinessErrorFailsWithoutRetry(t *testing.T) {
	t.Parallel()

	notification := testNotification(t, 1, domain.ChannelEmail, domain.TemplateOrderCreatedEmail)
	notifications := &stubNotifications{items: map[domain.NotificationID]domain.Notification{1: notification}}
	attempts := &stubAttempts{}
	sender := &stubSender{err: domain.ErrRecipientUnknown}

	status, err := newScenario(notifications, attempts, sender, fakeClock{time.Now()}).Send(context.Background(), 1)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if status != domain.NotificationStatusFailed {
		t.Errorf("статус = %s, ожидался failed", status)
	}
	if attempts.inserted[0].Attempt.Class != domain.AttemptClassBusiness {
		t.Errorf("класс попытки = %s", attempts.inserted[0].Attempt.Class)
	}
	if attempts.inserted[0].Attempt.Code != domain.ErrorCodeRecipientUnknown {
		t.Errorf("код причины = %s", attempts.inserted[0].Attempt.Code)
	}
	if notifications.items[1].NextAttemptAt != nil {
		t.Error("бизнес-ошибка не должна назначать повтор")
	}
}

func TestSendInfrastructureErrorSchedulesRetry(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	notification := testNotification(t, 1, domain.ChannelEmail, domain.TemplateOrderCreatedEmail)
	notifications := &stubNotifications{items: map[domain.NotificationID]domain.Notification{1: notification}}
	attempts := &stubAttempts{}
	sender := &stubSender{err: domain.ErrSendFailed}

	status, err := newScenario(notifications, attempts, sender, fakeClock{now}).Send(context.Background(), 1)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if status != domain.NotificationStatusError {
		t.Errorf("статус = %s, ожидался error", status)
	}
	saved := notifications.items[1]
	if saved.NextAttemptAt == nil || !saved.NextAttemptAt.Equal(now.Add(10*time.Second)) {
		t.Errorf("момент повтора = %v", saved.NextAttemptAt)
	}
	if attempts.inserted[0].Status != ports.AttemptStatusError {
		t.Errorf("статус попытки = %s", attempts.inserted[0].Status)
	}
	if attempts.inserted[0].Attempt.Class != domain.AttemptClassInfrastructure {
		t.Errorf("класс попытки = %s", attempts.inserted[0].Attempt.Class)
	}
}

func TestSendExhaustedAttemptsFails(t *testing.T) {
	t.Parallel()

	notification := testNotification(t, 1, domain.ChannelEmail, domain.TemplateOrderCreatedEmail)
	notification.Attempts = 2
	notification.Status = domain.NotificationStatusError

	notifications := &stubNotifications{items: map[domain.NotificationID]domain.Notification{1: notification}}
	attempts := &stubAttempts{}
	sender := &stubSender{err: domain.ErrSendFailed}

	status, _ := newScenario(notifications, attempts, sender, fakeClock{time.Now()}).Send(context.Background(), 1)
	if status != domain.NotificationStatusFailed {
		t.Errorf("статус = %s, ожидался failed", status)
	}
	if attempts.inserted[0].Attempt.Number != 3 {
		t.Errorf("номер попытки = %d, ожидался 3", attempts.inserted[0].Attempt.Number)
	}
}

func TestSendSkipsTerminalAndNotReady(t *testing.T) {
	t.Parallel()

	future := time.Now().Add(time.Hour)

	cases := []struct {
		name   string
		modify func(*domain.Notification)
	}{
		{"отправлено", func(n *domain.Notification) { n.Status = domain.NotificationStatusSent }},
		{"необработано", func(n *domain.Notification) { n.Status = domain.NotificationStatusFailed }},
		{"ждёт паузы", func(n *domain.Notification) { n.NextAttemptAt = &future }},
		{"отложено", func(n *domain.Notification) { n.DeferredUntil = &future }},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			notification := testNotification(t, 1, domain.ChannelEmail, domain.TemplateOrderCreatedEmail)
			testCase.modify(&notification)

			notifications := &stubNotifications{items: map[domain.NotificationID]domain.Notification{1: notification}}
			attempts := &stubAttempts{}
			sender := &stubSender{}

			if _, err := newScenario(notifications, attempts, sender, fakeClock{time.Now()}).Send(context.Background(), 1); err != nil {
				t.Fatalf("неожиданная ошибка: %v", err)
			}
			if sender.calls != 0 || len(attempts.inserted) != 0 || len(notifications.saved) != 0 {
				t.Error("неготовая или терминальная строка не должна отправляться")
			}
		})
	}
}

func TestRetryManually(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)

	failed := testNotification(t, 1, domain.ChannelEmail, domain.TemplateOrderCreatedEmail)
	failed.Status = domain.NotificationStatusFailed
	failed.Attempts = 4

	sent := testNotification(t, 2, domain.ChannelEmail, domain.TemplateOrderCreatedEmail)
	sent.Status = domain.NotificationStatusSent

	notifications := &stubNotifications{items: map[domain.NotificationID]domain.Notification{1: failed, 2: sent}}
	attempts := &stubAttempts{}
	scenario := newScenario(notifications, attempts, &stubSender{}, fakeClock{now})

	updated, err := scenario.RetryManually(context.Background(), 1)
	if err != nil {
		t.Fatalf("ручной повтор: %v", err)
	}
	if updated.Status != domain.NotificationStatusError || updated.Attempts != 4 || updated.ID != 1 {
		t.Errorf("итог повтора: статус %s, попытки %d, id %d", updated.Status, updated.Attempts, updated.ID)
	}
	if updated.NextAttemptAt == nil || !updated.NextAttemptAt.Equal(now) {
		t.Errorf("момент повтора = %v", updated.NextAttemptAt)
	}
	if len(notifications.items) != 2 {
		t.Error("ручной повтор не должен создавать новую строку")
	}

	if _, err := scenario.RetryManually(context.Background(), 2); !errors.Is(err, domain.ErrAlreadySent) {
		t.Errorf("ожидалась ошибка «уже отправлено», получено: %v", err)
	}
	if _, err := scenario.RetryManually(context.Background(), 99); !errors.Is(err, ports.ErrNotFound) {
		t.Errorf("ожидалась ошибка «не найдено», получено: %v", err)
	}
}

func TestPollerIsolatesRows(t *testing.T) {
	t.Parallel()

	first := testNotification(t, 1, domain.ChannelEmail, domain.TemplateOrderCreatedEmail)
	second := testNotification(t, 2, domain.ChannelEmail, domain.TemplateOrderCreatedEmail)
	third := testNotification(t, 3, domain.ChannelEmail, domain.TemplateOrderCreatedEmail)

	base := &stubNotifications{
		items: map[domain.NotificationID]domain.Notification{1: first, 2: second, 3: third},
		claim: []domain.Notification{first, second, third},
	}
	attempts := &stubAttempts{}

	// Вторая строка падает при чтении, первая и третья отправляются.
	rows := &routingNotifications{base: base, failing: 2}
	service := newScenario(rows, attempts, &stubSender{}, fakeClock{time.Now()})

	poller := sending.NewPoller(service, rows, nil, 10, time.Second)
	summary, err := poller.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("проход поллера: %v", err)
	}

	if summary.Claimed != 3 || summary.Sent != 2 || summary.Errors != 1 {
		t.Errorf("сводка = %+v", summary)
	}
	if base.items[1].Status != domain.NotificationStatusSent || base.items[3].Status != domain.NotificationStatusSent {
		t.Error("исправные строки должны быть отправлены")
	}
	if base.items[2].Status == domain.NotificationStatusSent {
		t.Error("строка со сбоем не должна считаться отправленной")
	}
}

// routingNotifications возвращает ошибку для одной строки.
type routingNotifications struct {
	base    *stubNotifications
	failing domain.NotificationID
}

func (r *routingNotifications) FindByID(_ context.Context, _ ports.Querier, id domain.NotificationID) (domain.Notification, error) {
	if id == r.failing {
		return domain.Notification{}, fmt.Errorf("%w: строка", ports.ErrStorage)
	}
	return r.base.FindByID(context.Background(), nil, id)
}

func (r *routingNotifications) Save(ctx context.Context, q ports.Querier, notification domain.Notification, expected domain.NotificationStatus) (domain.Notification, error) {
	return r.base.Save(ctx, q, notification, expected)
}

func (r *routingNotifications) ClaimReady(context.Context, int) ([]domain.Notification, error) {
	return r.base.claim, nil
}

func (r *routingNotifications) FindLastByOrderRole(context.Context, ports.Querier, domain.OrderID, domain.RecipientRole) (domain.Notification, error) {
	return domain.Notification{}, ports.ErrNotFound
}

func (r *routingNotifications) Insert(context.Context, ports.Querier, domain.Notification) (domain.Notification, error) {
	return domain.Notification{}, nil
}

func (r *routingNotifications) ListPage(
	context.Context,
	ports.Querier,
	ports.NotificationPageFilter,
) ([]domain.Notification, error) {
	return nil, nil
}

func (r *routingNotifications) List(context.Context, ports.Querier, ports.NotificationFilter) ([]domain.Notification, error) {
	return nil, nil
}

func TestPollerRecoversPanic(t *testing.T) {
	t.Parallel()

	notification := testNotification(t, 1, domain.ChannelEmail, domain.TemplateOrderCreatedEmail)
	notifications := &stubNotifications{
		items: map[domain.NotificationID]domain.Notification{1: notification},
		claim: []domain.Notification{notification},
	}
	attempts := &stubAttempts{}

	service := newScenario(notifications, attempts, &stubSender{panic: true}, fakeClock{time.Now()})
	poller := sending.NewPoller(service, notifications, nil, 10, time.Second)

	summary, err := poller.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("проход поллера: %v", err)
	}
	if summary.Failed != 1 || summary.Errors != 0 {
		t.Errorf("сводка = %+v, ожидался окончательный отказ", summary)
	}
	if notifications.items[1].Status != domain.NotificationStatusFailed {
		t.Error("паника канала должна давать окончательный отказ")
	}
}
