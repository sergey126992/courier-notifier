package integration_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/dlq"
	"github.com/sergey126992/courier-notifier/internal/app/events"
	"github.com/sergey126992/courier-notifier/internal/app/outbox"
	"github.com/sergey126992/courier-notifier/internal/app/preferences"
	"github.com/sergey126992/courier-notifier/internal/app/sending"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/infra/clock"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// preferenceEnabled — каналы, включённые в тестовом окружении.
func preferenceEnabled() domain.ChannelSet {
	return domain.NewChannelSet(domain.ChannelEmail, domain.ChannelPush)
}

// preferenceRules собирает правила проверки настроек для проверок.
func preferenceRules(t *testing.T) domain.PreferenceRules {
	t.Helper()

	rules, err := domain.NewPreferenceRules(map[domain.RecipientRole][]domain.EventType{
		domain.RecipientRoleSender: {
			domain.EventTypeOrderCreated, domain.EventTypeOrderAssigned,
			domain.EventTypeOrderPickedUp, domain.EventTypeOrderDelivered,
			domain.EventTypeOrderFailed, domain.EventTypeOrderCancelled,
		},
		domain.RecipientRoleCourier: {domain.EventTypeOrderAssigned, domain.EventTypeOrderCancelled},
	}, []domain.EventType{domain.EventTypeOrderDelivered, domain.EventTypeOrderFailed})
	if err != nil {
		t.Fatalf("правила настроек: %v", err)
	}

	return rules
}

// dispatchRules собирает правила тихих часов и критичных событий.
func dispatchRules(t *testing.T) domain.DispatchRules {
	t.Helper()

	rules, err := domain.NewDispatchRules(
		[]domain.EventType{domain.EventTypeOrderDelivered, domain.EventTypeOrderFailed},
		[]domain.Channel{domain.ChannelPush, domain.ChannelTelegram},
	)
	if err != nil {
		t.Fatalf("правила отправки: %v", err)
	}

	return rules
}

// newPreferenceService собирает сценарий настроек на тестовой базе.
func newPreferenceService(t *testing.T) *preferences.Service {
	t.Helper()

	pool := requirePool(t)

	return &preferences.Service{
		Transactions:  pool,
		Queries:       pool,
		Preferences:   postgres.NewPreferenceRepository("Europe/Moscow"),
		Policy:        domain.DefaultPolicy(),
		Rules:         preferenceRules(t),
		Enabled:       preferenceEnabled(),
		DefaultLocale: domain.DefaultLocale(),
	}
}

// newPreferenceResolver собирает подбор каналов на тестовой базе.
func newPreferenceResolver(t *testing.T) *preferences.Resolver {
	t.Helper()

	enabled := preferenceEnabled()

	return &preferences.Resolver{
		Preferences: postgres.NewPreferenceRepository("Europe/Moscow"),
		Policy:      domain.DefaultPolicy(),
		Enabled:     enabled,
		Availability: preferences.Availability{
			Contacts: postgres.NewContactRepository(),
			Bindings: postgres.NewChannelBindingRepository(),
			Tokens:   postgres.NewDeviceTokenRepository(),
			Enabled:  enabled,
		},
		Priority: []domain.Channel{domain.ChannelPush, domain.ChannelTelegram, domain.ChannelEmail},
	}
}

// preferenceProcessor собирает сценарий события заказа с настройками.
func preferenceProcessor(t *testing.T, consumer string, hooks []sending.FinalizeHook) *events.OrderProcessor {
	t.Helper()

	pool := requirePool(t)

	return events.NewOrderProcessor(events.OrderOptions{
		Transactions:  pool,
		Notifications: postgres.NewNotificationRepository(pool),
		Inbox:         postgres.NewInboxRepository(),
		Dedup:         postgres.NewDedupRepository(),
		Policy:        domain.DefaultPolicy(),
		Enabled:       preferenceEnabled(),
		Clock:         clock.New(),
		ConsumerName:  consumer,
		Stream:        "orders",
		Resolver:      newPreferenceResolver(t),
		Rules:         dispatchRules(t),
		Hooks:         hooks,
	})
}

// finalizeHooks собирает побочные эффекты терминального отказа.
func finalizeHooks() []sending.FinalizeHook {
	return []sending.FinalizeHook{
		dlq.NewWriter(postgres.NewDlqRepository()).Record,
		outbox.NewRecorder(postgres.NewOutboxRepository(), eventLogger()).Record,
	}
}

// preferenceEvent собирает событие заказа для прямого вызова сценария.
func preferenceEvent(t *testing.T, messageID, eventID string, eventType domain.EventType, orderID, senderID int64) ports.InboundEvent {
	t.Helper()

	payload := fmt.Sprintf(`{"event_id":%q,"order_id":%d,"tracking_code":"KRG-PREF-%d","sender_id":%d}`,
		eventID, orderID, orderID, senderID)

	return ports.InboundEvent{
		MessageID:     messageID,
		EventType:     eventType.String(),
		SchemaVersion: "v1",
		CorrelationID: "req-pref-" + messageID,
		OccurredAt:    time.Now().UTC(),
		Payload:       []byte(payload),
	}
}

// journalRow — строка журнала для проверок.
type journalRow struct {
	channel      string
	status       string
	lastError    string
	deferredTill *time.Time
	fallbackFrom *int64
}

// journalRows читает строки журнала события.
func journalRows(t *testing.T, eventID string) []journalRow {
	t.Helper()

	rows, err := requirePool(t).Query(testContext(t), `SELECT channel, status, COALESCE(last_error_code, ''),
			deferred_until, fallback_from_notification_id
		FROM notifications WHERE event_id = $1::uuid ORDER BY id`, eventID)
	if err != nil {
		t.Fatalf("чтение строк журнала: %v", err)
	}
	defer rows.Close()

	var journal []journalRow
	for rows.Next() {
		var row journalRow
		if err := rows.Scan(&row.channel, &row.status, &row.lastError, &row.deferredTill, &row.fallbackFrom); err != nil {
			t.Fatalf("чтение строки журнала: %v", err)
		}
		journal = append(journal, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("чтение строк журнала: %v", err)
	}

	return journal
}

// outboxStatuses читает типы и статусы обратных событий по идентификатору события.
func outboxStatuses(t *testing.T, eventID string) []string {
	t.Helper()

	rows, err := requirePool(t).Query(testContext(t),
		`SELECT event_type FROM outbox_messages WHERE payload->>'event_id' = $1 ORDER BY id`, eventID)
	if err != nil {
		t.Fatalf("чтение обратных событий: %v", err)
	}
	defer rows.Close()

	var statuses []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			t.Fatalf("чтение обратного события: %v", err)
		}
		statuses = append(statuses, value)
	}

	return statuses
}

func TestPreferenceRepositoryUpsertAndReset(t *testing.T) {
	requirePool(t)
	service := newPreferenceService(t)
	recipientID := domain.RecipientID(nextOrderID())
	ctx := testContext(t)

	rows := []domain.PreferenceRequest{{
		EventType:  domain.EventTypeOrderCreated,
		Channels:   []domain.Channel{domain.ChannelPush, domain.ChannelEmail},
		QuietHours: &domain.PreferenceValues{From: "22:00", To: "08:00", Timezone: "Europe/Moscow"},
		Locale:     "ru",
	}}

	preferences, err := service.Save(ctx, recipientID, rows, nil)
	if err != nil {
		t.Fatalf("сохранение набора: %v", err)
	}

	var saved *domain.EffectivePreference
	for index := range preferences {
		if preferences[index].EventType == domain.EventTypeOrderCreated {
			saved = &preferences[index]
		}
	}
	if saved == nil || saved.Source != domain.PreferenceSourceUser || len(saved.Channels) != 2 || saved.QuietHours == nil {
		t.Fatalf("эффективная настройка после сохранения: %+v", saved)
	}

	// Повторное сохранение того же набора не создаёт вторую строку.
	if _, opErr := service.Save(ctx, recipientID, rows, nil); opErr != nil {
		t.Fatalf("повторное сохранение: %v", opErr)
	}
	if got := countRows(t, requirePool(t), `SELECT count(*) FROM notification_preferences WHERE user_id = $1`, int64(recipientID)); got != 1 {
		t.Fatalf("строк настроек %d, ожидалось 1", got)
	}

	// Сброс возвращает значение матрицы.
	if _, opErr := service.Save(ctx, recipientID, []domain.PreferenceRequest{
		{EventType: domain.EventTypeOrderCreated, Reset: true},
	}, nil); opErr != nil {
		t.Fatalf("сброс настройки: %v", opErr)
	}
	if got := countRows(t, requirePool(t), `SELECT count(*) FROM notification_preferences WHERE user_id = $1`, int64(recipientID)); got != 0 {
		t.Fatalf("после сброса строк %d, ожидалось 0", got)
	}

	defaults, err := service.Effective(ctx, recipientID, nil)
	if err != nil {
		t.Fatalf("выдача настроек: %v", err)
	}
	for _, preference := range defaults {
		if preference.EventType != domain.EventTypeOrderCreated {
			continue
		}
		if preference.Source != domain.PreferenceSourceDefault || len(preference.Channels) != 1 || preference.Channels[0] != domain.ChannelEmail {
			t.Fatalf("после сброса ожидалась матрица: %+v", preference)
		}
	}
}

func TestOrderEventAppliesPreferences(t *testing.T) {
	requirePool(t)
	service := newPreferenceService(t)
	contacts := postgres.NewContactRepository()
	senderID := nextOrderID()
	insertContact(t, contacts, senderID, "sender-pref@example.test")
	insertDeviceToken(t, senderID)

	recipientID := domain.RecipientID(senderID)
	if _, err := service.Save(testContext(t), recipientID, []domain.PreferenceRequest{{
		EventType: domain.EventTypeOrderCancelled,
		Channels:  []domain.Channel{domain.ChannelPush, domain.ChannelEmail},
		Locale:    "ru",
	}}, nil); err != nil {
		t.Fatalf("сохранение настройки: %v", err)
	}

	eventID := newUUID(t)
	processor := preferenceProcessor(t, "prefs-apply", nil)
	result, err := processor.Process(testContext(t), preferenceEvent(t, newUUID(t), eventID, domain.EventTypeOrderCancelled, nextOrderID(), senderID))
	if err != nil {
		t.Fatalf("обработка события: %v", err)
	}
	if result.Created != 2 {
		t.Fatalf("создано строк %d, ожидалось 2: %+v", result.Created, result)
	}

	journal := journalRows(t, eventID)
	if len(journal) != 2 || journal[0].channel != "push" || journal[1].channel != "email" {
		t.Fatalf("строки журнала = %+v", journal)
	}

	// Сужение набора: остаётся только email.
	eventID = newUUID(t)
	if _, err := service.Save(testContext(t), recipientID, []domain.PreferenceRequest{{
		EventType: domain.EventTypeOrderCancelled,
		Channels:  []domain.Channel{domain.ChannelEmail},
		Locale:    "ru",
	}}, nil); err != nil {
		t.Fatalf("сохранение настройки: %v", err)
	}
	if _, err := processor.Process(testContext(t), preferenceEvent(t, newUUID(t), eventID, domain.EventTypeOrderCancelled, nextOrderID(), senderID)); err != nil {
		t.Fatalf("обработка события: %v", err)
	}
	journal = journalRows(t, eventID)
	if len(journal) != 1 || journal[0].channel != "email" {
		t.Fatalf("суженный набор = %+v", journal)
	}
}

func TestOrderEventEmptyPreferenceSkipsNotify(t *testing.T) {
	requirePool(t)
	service := newPreferenceService(t)
	contacts := postgres.NewContactRepository()
	senderID := nextOrderID()
	insertContact(t, contacts, senderID, "sender-silent@example.test")

	if _, err := service.Save(testContext(t), domain.RecipientID(senderID), []domain.PreferenceRequest{{
		EventType: domain.EventTypeOrderCreated,
		Locale:    "ru",
	}}, nil); err != nil {
		t.Fatalf("сохранение настройки: %v", err)
	}

	eventID := newUUID(t)
	messageID := newUUID(t)
	processor := preferenceProcessor(t, "prefs-silent", finalizeHooks())

	result, err := processor.Process(testContext(t), preferenceEvent(t, messageID, eventID, domain.EventTypeOrderCreated, nextOrderID(), senderID))
	if err != nil {
		t.Fatalf("обработка события: %v", err)
	}
	if result.Created != 0 || result.Status != domain.InboxStatusSkipped {
		t.Fatalf("итог обработки = %+v", result)
	}
	if got := countNotificationsByEvent(t, eventID); got != 0 {
		t.Fatalf("строк журнала %d, ожидалось 0", got)
	}
	if statuses := outboxStatuses(t, eventID); len(statuses) != 0 {
		t.Fatalf("обратных событий %d, ожидалось 0: %v", len(statuses), statuses)
	}
	if got, code := inboxState(t, messageID); got != "skipped" {
		t.Fatalf("состояние Inbox = %q/%q", got, code)
	}
}

func TestOrderEventDefersQuietHours(t *testing.T) {
	requirePool(t)
	service := newPreferenceService(t)
	contacts := postgres.NewContactRepository()
	senderID := nextOrderID()
	insertContact(t, contacts, senderID, "sender-quiet@example.test")
	insertDeviceToken(t, senderID)

	now := time.Now().UTC()
	window := &domain.PreferenceValues{
		From:     now.Add(-time.Hour).Format("15:04"),
		To:       now.Add(time.Hour).Format("15:04"),
		Timezone: "UTC",
	}

	// Некритичное событие: push откладывается, письмо уходит сразу.
	if _, err := service.Save(testContext(t), domain.RecipientID(senderID), []domain.PreferenceRequest{{
		EventType:  domain.EventTypeOrderCancelled,
		Channels:   []domain.Channel{domain.ChannelPush, domain.ChannelEmail},
		QuietHours: window,
		Locale:     "ru",
	}}, nil); err != nil {
		t.Fatalf("сохранение настройки: %v", err)
	}

	processor := preferenceProcessor(t, "prefs-quiet", nil)

	eventID := newUUID(t)
	if _, err := processor.Process(testContext(t), preferenceEvent(t, newUUID(t), eventID, domain.EventTypeOrderCancelled, nextOrderID(), senderID)); err != nil {
		t.Fatalf("обработка события: %v", err)
	}

	journal := journalRows(t, eventID)
	if len(journal) != 2 {
		t.Fatalf("строк журнала = %+v", journal)
	}
	if journal[0].channel != "push" || journal[0].deferredTill == nil || !journal[0].deferredTill.After(now) {
		t.Fatalf("push должен быть отложен: %+v", journal[0])
	}
	if journal[1].channel != "email" || journal[1].deferredTill != nil {
		t.Fatalf("письмо не должно откладываться: %+v", journal[1])
	}

	// Критичное событие окно игнорирует.
	if _, err := service.Save(testContext(t), domain.RecipientID(senderID), []domain.PreferenceRequest{{
		EventType:  domain.EventTypeOrderDelivered,
		Channels:   []domain.Channel{domain.ChannelEmail, domain.ChannelPush},
		QuietHours: window,
		Locale:     "ru",
	}}, nil); err != nil {
		t.Fatalf("сохранение настройки: %v", err)
	}

	eventID = newUUID(t)
	if _, err := processor.Process(testContext(t), preferenceEvent(t, newUUID(t), eventID, domain.EventTypeOrderDelivered, nextOrderID(), senderID)); err != nil {
		t.Fatalf("обработка события: %v", err)
	}
	for _, row := range journalRows(t, eventID) {
		if row.deferredTill != nil {
			t.Fatalf("критичное событие не должно откладываться: %+v", row)
		}
	}
}

func TestOrderEventAllChannelsUnavailable(t *testing.T) {
	requirePool(t)

	senderID := nextOrderID()
	eventID := newUUID(t)
	messageID := newUUID(t)

	processor := preferenceProcessor(t, "prefs-unavailable", finalizeHooks())
	result, err := processor.Process(testContext(t), preferenceEvent(t, messageID, eventID, domain.EventTypeOrderCreated, nextOrderID(), senderID))
	if err != nil {
		t.Fatalf("обработка события: %v", err)
	}
	if result.Created != 1 {
		t.Fatalf("создано строк %d, ожидалось 1: %+v", result.Created, result)
	}

	journal := journalRows(t, eventID)
	if len(journal) != 1 || journal[0].status != "failed" || journal[0].lastError != domain.ErrorCodeChannelUnavailable.String() {
		t.Fatalf("строка отказа = %+v", journal)
	}

	statuses := outboxStatuses(t, eventID)
	if len(statuses) != 1 || statuses[0] != outbox.EventFailed {
		t.Fatalf("обратные события = %v", statuses)
	}

	if got := countRows(t, requirePool(t), `SELECT count(*) FROM dlq_entries WHERE event_id = $1::uuid AND state = 'open'`, eventID); got != 1 {
		t.Fatalf("записей очереди отказов %d, ожидалось 1", got)
	}

	// Повторная доставка того же сообщения второго эффекта не даёт.
	if _, err := processor.Process(testContext(t), preferenceEvent(t, messageID, eventID, domain.EventTypeOrderCreated, nextOrderID(), senderID)); err != nil {
		t.Fatalf("повторная обработка: %v", err)
	}
	if got := countNotificationsByEvent(t, eventID); got != 1 {
		t.Fatalf("после повтора строк %d, ожидалось 1", got)
	}
	if statuses := outboxStatuses(t, eventID); len(statuses) != 1 {
		t.Fatalf("после повтора обратных событий %d, ожидалось 1", len(statuses))
	}
}

func TestPreferenceReadsStoredValues(t *testing.T) {
	requirePool(t)

	recipient := nextOrderID()
	pool := requirePool(t)

	// Испорченное окно и неизвестный канал в строке: выдача не падает,
	// таймзона заменяется значением по умолчанию, чужой канал отбрасывается.
	if _, err := pool.Exec(testContext(t), `INSERT INTO notification_preferences (
			user_id, event_type, channels, quiet_hours, locale, critical_override
		) VALUES ($1, 'order.created', '["email","sms"]'::jsonb,
			'{"from":"22:00","to":"08:00","timezone":"Mars/Olympus"}'::jsonb, 'ru', false)`,
		recipient); err != nil {
		t.Fatalf("вставка испорченной настройки: %v", err)
	}

	service := newPreferenceService(t)
	preferences, err := service.Effective(testContext(t), domain.RecipientID(recipient), nil)
	if err != nil {
		t.Fatalf("выдача действующих настроек: %v", err)
	}

	for _, preference := range preferences {
		if preference.EventType != domain.EventTypeOrderCreated {
			continue
		}
		if preference.Source != domain.PreferenceSourceUser || len(preference.Channels) != 1 || preference.Channels[0] != domain.ChannelEmail {
			t.Fatalf("неизвестный канал не отброшен: %+v", preference)
		}
		if preference.QuietHours == nil || preference.QuietHours.Timezone() != "Europe/Moscow" {
			t.Fatalf("таймзона окна не заменена: %+v", preference.QuietHours)
		}
		return
	}

	t.Fatal("строка настройки не выдана")
}
