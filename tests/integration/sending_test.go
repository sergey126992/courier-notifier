package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/clock"
	"github.com/sergey126992/courier-notifier/internal/infra/mail"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/infra/push"
	"github.com/sergey126992/courier-notifier/internal/ports"
	"github.com/sergey126992/courier-notifier/templates"
)

// smtpAddress возвращает адрес тестового SMTP или пропускает проверку.
func smtpAddress(t *testing.T) (string, int) {
	t.Helper()

	address := os.Getenv("NOTIFIER_TEST_SMTP_ADDR")
	if address == "" {
		t.Skip("нет NOTIFIER_TEST_SMTP_ADDR: проверки отправки писем пропущены")
	}

	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatalf("адрес SMTP должен быть host:port: %v", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("порт SMTP должен быть числом: %v", err)
	}

	return host, port
}

// mailpitBaseURL возвращает адрес API локального почтового ящика.
func mailpitBaseURL() string {
	if value := os.Getenv("NOTIFIER_TEST_MAILPIT_URL"); value != "" {
		return strings.TrimRight(value, "/")
	}
	return "http://127.0.0.1:8026"
}

// sendFixture — собранный сценарий отправки на тестовой базе.
type sendFixture struct {
	scenario      *sending.Scenario
	notifications *postgres.NotificationRepository
	contacts      *postgres.ContactRepository
}

// newSendFixture собирает сценарий с выбранным адресом SMTP.
func newSendFixture(t *testing.T, host string, port int) *sendFixture {
	t.Helper()

	requirePool(t)

	backoff, err := domain.NewBackoff([]time.Duration{10 * time.Second}, 3, 0, nil)
	if err != nil {
		t.Fatalf("расписание повторов: %v", err)
	}

	clockSource := clock.New()
	notifications := postgres.NewNotificationRepository(testPool)
	contacts := postgres.NewContactRepository()

	smtp := config.SMTPConfig{Host: host, Port: port, TLS: config.SMTPTLSNone, Timeout: 5 * time.Second, From: "notifier@kargo.local"}

	scenario := sending.NewScenario(sending.Options{
		Queries:       testPool,
		Transactions:  testPool,
		Notifications: notifications,
		Attempts:      postgres.NewAttemptRepository(),
		Senders: map[domain.Channel]ports.ChannelSender{
			domain.ChannelEmail: mail.NewSender(smtp, contacts, testPool),
			domain.ChannelPush: push.NewChannel(push.ChannelOptions{
				Tokens:   postgres.NewDeviceTokenRepository(),
				Queries:  testPool,
				Provider: push.NewFakeProvider(push.FakeOptions{Transactions: testPool, Messages: postgres.NewPushRepository(), Clock: clockSource}),
				Clock:    clockSource,
			}),
		},
		Texts:        sending.NewTexts(templates.FS, "https://example.test/track/{tracking_code}"),
		Backoff:      backoff,
		Clock:        clockSource,
		MessageLimit: 200,
	})

	return &sendFixture{scenario: scenario, notifications: notifications, contacts: contacts}
}

// insertContact сохраняет контакт получателя для проверки.
func insertContact(t *testing.T, contacts *postgres.ContactRepository, userID int64, email string) {
	t.Helper()

	if _, err := contacts.Upsert(testContext(t), testPool, ports.ContactRecord{
		UserID: userID,
		Email:  email,
		Locale: "ru",
	}); err != nil {
		t.Fatalf("контакт получателя не сохранён: %v", err)
	}
}

// mailpitMessage описывает письмо из API почтового ящика.
type mailpitMessage struct {
	ID      string `json:"ID"`
	Subject string `json:"Subject"`
	Text    string `json:"Text"`
	HTML    string `json:"HTML"`
	To      []struct {
		Address string `json:"Address"`
	} `json:"To"`
}

// waitMail ждёт письмо с номером заказа в теме и возвращает его.
func waitMail(t *testing.T, orderID string) mailpitMessage {
	t.Helper()

	client := &http.Client{Timeout: 5 * time.Second}
	deadline := time.Now().Add(20 * time.Second)

	for time.Now().Before(deadline) {
		var listing struct {
			Messages []struct {
				ID      string `json:"ID"`
				Subject string `json:"Subject"`
			} `json:"messages"`
		}
		if err := getJSON(client, mailpitBaseURL()+"/api/v1/messages?limit=100", &listing); err == nil {
			for _, item := range listing.Messages {
				if !strings.Contains(item.Subject, orderID) {
					continue
				}

				var message mailpitMessage
				if err := getJSON(client, mailpitBaseURL()+"/api/v1/message/"+item.ID, &message); err == nil {
					return message
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}

	t.Fatalf("письмо по заказу %s не появилось в ящике", orderID)

	return mailpitMessage{}
}

// getJSON читает JSON-ответ почтового ящика.
func getJSON(client *http.Client, url string, target any) error {
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("код ответа %d", response.StatusCode)
	}

	return json.NewDecoder(response.Body).Decode(target)
}

func TestEmailSendSuccess(t *testing.T) {
	host, port := smtpAddress(t)
	fixture := newSendFixture(t, host, port)

	userID := nextOrderID()
	insertContact(t, fixture.contacts, userID, "success@example.test")

	eventID := newUUID(t)
	notification := insertNotification(t, testPool, eventID, domain.RecipientID(userID), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	status, err := fixture.scenario.Send(testContext(t), notification.ID)
	if err != nil {
		t.Fatalf("отправка письма: %v", err)
	}
	if status != domain.NotificationStatusSent {
		t.Fatalf("статус = %s, ожидался sent", status)
	}

	saved := readNotification(t, notification.ID)
	if saved.Status != domain.NotificationStatusSent || saved.SentAt == nil {
		t.Error("строка журнала не зафиксировала успешную отправку")
	}

	attempts := attemptsFor(t, notification.ID)
	if len(attempts) != 1 || attempts[0].Status != ports.AttemptStatusSent {
		t.Errorf("попыток = %d, ожидалась одна успешная", len(attempts))
	}

	message := waitMail(t, string(notification.OrderID))
	if strings.Contains(message.Subject, "success@example.test") || strings.Contains(message.Text, "success@example.test") {
		t.Error("адрес получателя попал в письмо")
	}
	if !strings.Contains(message.Text, string(notification.TrackingCode)) {
		t.Error("в письме нет ссылки трекинга")
	}
}

func TestEmailMissingContactFails(t *testing.T) {
	host, port := smtpAddress(t)
	fixture := newSendFixture(t, host, port)

	userID := nextOrderID()
	eventID := newUUID(t)
	notification := insertNotification(t, testPool, eventID, domain.RecipientID(userID), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	status, err := fixture.scenario.Send(testContext(t), notification.ID)
	if err != nil {
		t.Fatalf("отправка без контакта: %v", err)
	}
	if status != domain.NotificationStatusFailed {
		t.Fatalf("статус = %s, ожидался failed", status)
	}

	saved := readNotification(t, notification.ID)
	if string(saved.LastErrorCode) != "NOTIFICATION_RECIPIENT_UNKNOWN" {
		t.Errorf("код причины = %s", saved.LastErrorCode)
	}
	if saved.NextAttemptAt != nil {
		t.Error("бизнес-причина не должна назначать повтор")
	}

	attempts := attemptsFor(t, notification.ID)
	if len(attempts) != 1 || attempts[0].Status != ports.AttemptStatusFailed {
		t.Errorf("попытка = %+v", attempts)
	}
	if attempts[0].Attempt.Code != domain.ErrorCodeRecipientUnknown {
		t.Errorf("код попытки = %s", attempts[0].Attempt.Code)
	}
}

func TestEmailUnavailableSMTPIsError(t *testing.T) {
	smtpAddress(t)

	// Порт 1 закрыт: подключение отклоняется сразу, сетевого ожидания нет.
	fixture := newSendFixture(t, "127.0.0.1", 1)

	userID := nextOrderID()
	insertContact(t, fixture.contacts, userID, "unavailable@example.test")

	eventID := newUUID(t)
	notification := insertNotification(t, testPool, eventID, domain.RecipientID(userID), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	status, err := fixture.scenario.Send(testContext(t), notification.ID)
	if err != nil {
		t.Fatalf("отправка при недоступном SMTP: %v", err)
	}
	if status != domain.NotificationStatusError {
		t.Fatalf("статус = %s, ожидался error", status)
	}

	saved := readNotification(t, notification.ID)
	if saved.NextAttemptAt == nil {
		t.Error("инфраструктурный сбой должен назначать повтор")
	}

	attempts := attemptsFor(t, notification.ID)
	if len(attempts) != 1 || attempts[0].Status != ports.AttemptStatusError {
		t.Errorf("попытка = %+v", attempts)
	}
	if attempts[0].Attempt.Class != domain.AttemptClassInfrastructure {
		t.Errorf("класс попытки = %s", attempts[0].Attempt.Class)
	}
}

func TestFakePushWritesJournal(t *testing.T) {
	smtpAddress(t)
	fixture := newSendFixture(t, "127.0.0.1", 1)

	userID := nextOrderID()
	insertDeviceToken(t, userID)
	eventID := newUUID(t)
	notification := insertNotification(t, testPool, eventID, domain.RecipientID(userID), domain.ChannelPush, domain.EventTypeOrderAssigned, domain.TemplateOrderAssignedPush)

	status, err := fixture.scenario.Send(testContext(t), notification.ID)
	if err != nil {
		t.Fatalf("отправка push: %v", err)
	}
	if status != domain.NotificationStatusSent {
		t.Fatalf("статус = %s, ожидался sent", status)
	}

	var body string
	if err := testPool.QueryRow(testContext(t),
		`SELECT body FROM push_messages WHERE notification_id = $1`, notification.ID.Int64()).Scan(&body); err != nil {
		t.Fatalf("сообщение push не записано: %v", err)
	}
	if strings.Contains(body, "@") {
		t.Error("в тексте push похоже на адрес почты")
	}
}

func TestPushWriteFailureIsInfrastructure(t *testing.T) {
	smtpAddress(t)
	requirePool(t)

	backoff, err := domain.NewBackoff([]time.Duration{10 * time.Second}, 3, 0, nil)
	if err != nil {
		t.Fatalf("расписание повторов: %v", err)
	}

	clockSource := clock.New()
	notifications := postgres.NewNotificationRepository(testPool)
	scenario := sending.NewScenario(sending.Options{
		Queries:       testPool,
		Transactions:  testPool,
		Notifications: notifications,
		Attempts:      postgres.NewAttemptRepository(),
		Senders: map[domain.Channel]ports.ChannelSender{
			domain.ChannelPush: push.NewChannel(push.ChannelOptions{
				Tokens:  postgres.NewDeviceTokenRepository(),
				Queries: testPool,
				Provider: push.NewFakeProvider(push.FakeOptions{
					Transactions: failingBeginner{},
					Messages:     postgres.NewPushRepository(),
					Clock:        clockSource,
				}),
				Clock: clockSource,
			}),
		},
		Texts:        sending.NewTexts(templates.FS, "https://example.test/track/{tracking_code}"),
		Backoff:      backoff,
		Clock:        clockSource,
		MessageLimit: 200,
	})

	userID := nextOrderID()
	insertDeviceToken(t, userID)
	eventID := newUUID(t)
	notification := insertNotification(t, testPool, eventID, domain.RecipientID(userID), domain.ChannelPush, domain.EventTypeOrderAssigned, domain.TemplateOrderAssignedPush)

	status, err := scenario.Send(testContext(t), notification.ID)
	if err != nil {
		t.Fatalf("отправка push при сбое записи: %v", err)
	}
	if status != domain.NotificationStatusError {
		t.Fatalf("статус = %s, ожидался error", status)
	}

	attempts := attemptsFor(t, notification.ID)
	if len(attempts) != 1 || attempts[0].Attempt.Code != domain.ErrorCodeSendFailed {
		t.Errorf("попытка = %+v", attempts)
	}
}

// failingBeginner — транзакция, которая не открывается.
type failingBeginner struct{}

func (failingBeginner) BeginTx(context.Context) (ports.Tx, error) {
	return nil, errors.New("нет соединения")
}

func TestManualRetryKeepsSameRow(t *testing.T) {
	smtpAddress(t)
	fixture := newSendFixture(t, "127.0.0.1", 1)

	eventID := newUUID(t)
	notification := insertNotification(t, testPool, eventID, domain.RecipientID(nextOrderID()), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	if _, err := testPool.Exec(testContext(t),
		`UPDATE notifications SET status = 'failed', last_error_code = 'NOTIFICATION_SEND_FAILED', attempts = 3 WHERE id = $1`,
		notification.ID.Int64()); err != nil {
		t.Fatalf("подготовка отказа: %v", err)
	}
	before := countRows(t, requirePool(t), `SELECT count(*) FROM notifications`)

	updated, err := fixture.scenario.RetryManually(testContext(t), notification.ID)
	if err != nil {
		t.Fatalf("ручной повтор: %v", err)
	}
	if updated.Status != domain.NotificationStatusError || updated.Attempts != 3 || updated.ID != notification.ID {
		t.Errorf("итог повтора: статус %s, попытки %d, id %d", updated.Status, updated.Attempts, updated.ID)
	}

	after := countRows(t, requirePool(t), `SELECT count(*) FROM notifications`)
	if before != after {
		t.Error("ручной повтор создал новую строку журнала")
	}

	sent := insertNotification(t, testPool, newUUID(t), domain.RecipientID(nextOrderID()), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)
	if _, err := testPool.Exec(testContext(t), `UPDATE notifications SET status = 'sent' WHERE id = $1`, sent.ID.Int64()); err != nil {
		t.Fatalf("подготовка отправленной строки: %v", err)
	}
	if _, err := fixture.scenario.RetryManually(testContext(t), sent.ID); !errors.Is(err, domain.ErrAlreadySent) {
		t.Errorf("ожидалась ошибка «уже отправлено», получено: %v", err)
	}
}

func TestDeferredRowsAreNotClaimed(t *testing.T) {
	smtpAddress(t)
	fixture := newSendFixture(t, "127.0.0.1", 1)

	eventID := newUUID(t)
	future := insertNotification(t, testPool, eventID, domain.RecipientID(nextOrderID()), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	if _, err := testPool.Exec(testContext(t),
		`UPDATE notifications SET next_attempt_at = now() + interval '1 hour' WHERE id = $1`,
		future.ID.Int64()); err != nil {
		t.Fatalf("перенос повтора: %v", err)
	}

	claimed, err := fixture.notifications.ClaimReady(testContext(t), 100)
	if err != nil {
		t.Fatalf("выборка готовых строк: %v", err)
	}
	for _, item := range claimed {
		if item.ID == future.ID {
			t.Error("отложенная строка попала в выборку")
		}
	}
}

// readNotification читает строку журнала.
func readNotification(t *testing.T, id domain.NotificationID) domain.Notification {
	t.Helper()

	notification, err := postgres.NewNotificationRepository(testPool).FindByID(testContext(t), testPool, id)
	if err != nil {
		t.Fatalf("чтение уведомления: %v", err)
	}
	return notification
}

// attemptsFor читает историю попыток строки.
func attemptsFor(t *testing.T, id domain.NotificationID) []ports.AttemptRecord {
	t.Helper()

	records, err := postgres.NewAttemptRepository().ListByNotification(testContext(t), testPool, id)
	if err != nil {
		t.Fatalf("чтение попыток: %v", err)
	}
	return records
}

func TestStaleQueuedRowIsClaimedAgain(t *testing.T) {
	smtpAddress(t)
	fixture := newSendFixture(t, "127.0.0.1", 1)

	stale := insertNotification(t, testPool, newUUID(t), domain.RecipientID(nextOrderID()), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)
	fresh := insertNotification(t, testPool, newUUID(t), domain.RecipientID(nextOrderID()), domain.ChannelEmail, domain.EventTypeOrderCreated, domain.TemplateOrderCreatedEmail)

	if _, err := testPool.Exec(testContext(t),
		`UPDATE notifications SET status = 'queued', updated_at = now() - interval '10 minutes' WHERE id = $1`,
		stale.ID.Int64()); err != nil {
		t.Fatalf("подготовка зависшей строки: %v", err)
	}
	if _, err := testPool.Exec(testContext(t),
		`UPDATE notifications SET status = 'queued' WHERE id = $1`, fresh.ID.Int64()); err != nil {
		t.Fatalf("подготовка строки в работе: %v", err)
	}

	claimed, err := fixture.notifications.ClaimReady(testContext(t), 100)
	if err != nil {
		t.Fatalf("выборка готовых строк: %v", err)
	}

	found := map[domain.NotificationID]bool{}
	for _, item := range claimed {
		found[item.ID] = true
	}
	if !found[stale.ID] {
		t.Error("зависшая строка должна вернуться в выборку")
	}
	if found[fresh.ID] {
		t.Error("строка в работе не должна выбираться повторно")
	}
}
