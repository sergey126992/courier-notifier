package preferences

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// memoryPreferences — настройки в памяти для проверок сценария.
type memoryPreferences struct {
	rows  map[domain.EventType]domain.Preference
	saved int
}

func newMemoryPreferences() *memoryPreferences {
	return &memoryPreferences{rows: make(map[domain.EventType]domain.Preference)}
}

func (m *memoryPreferences) Find(_ context.Context, _ ports.Querier, recipientID domain.RecipientID, eventType domain.EventType) (domain.Preference, error) {
	preference, ok := m.rows[eventType]
	if !ok {
		return domain.Preference{}, fmt.Errorf("%w: настройка %s", ports.ErrNotFound, eventType)
	}
	if preference.RecipientID != recipientID {
		return domain.Preference{}, fmt.Errorf("%w: настройка %s", ports.ErrNotFound, eventType)
	}
	return preference, nil
}

func (m *memoryPreferences) ListByUser(_ context.Context, _ ports.Querier, recipientID domain.RecipientID) ([]domain.Preference, error) {
	preferences := make([]domain.Preference, 0, len(m.rows))
	for _, preference := range m.rows {
		if preference.RecipientID == recipientID {
			preferences = append(preferences, preference)
		}
	}
	return preferences, nil
}

func (m *memoryPreferences) Upsert(_ context.Context, _ ports.Querier, preference domain.Preference) (domain.Preference, error) {
	m.rows[preference.EventType] = preference
	m.saved++
	return preference, nil
}

func (m *memoryPreferences) Delete(_ context.Context, _ ports.Querier, recipientID domain.RecipientID, eventType domain.EventType) error {
	delete(m.rows, eventType)
	return nil
}

// memoryTx — транзакция без базы: сценарий проверяет правила, не SQL.
type memoryTx struct {
	commits int
}

func (t *memoryTx) Exec(context.Context, string, ...any) (ports.Result, error) {
	return nil, errors.New("операция не используется")
}

func (t *memoryTx) Query(context.Context, string, ...any) (ports.Rows, error) {
	return nil, errors.New("операция не используется")
}

func (t *memoryTx) QueryRow(context.Context, string, ...any) ports.Row {
	return nil
}

func (t *memoryTx) Commit(context.Context) error   { t.commits++; return nil }
func (t *memoryTx) Rollback(context.Context) error { return nil }

// memoryTransactions открывает транзакцию в памяти.
type memoryTransactions struct{ tx *memoryTx }

func (m *memoryTransactions) BeginTx(context.Context) (ports.Tx, error) {
	m.tx = &memoryTx{}
	return m.tx, nil
}

// fakeContacts отдаёт контакт только известным получателям.
type fakeContacts struct{ emails map[int64]string }

func (f fakeContacts) Upsert(context.Context, ports.Querier, ports.ContactRecord) (ports.ContactRecord, error) {
	return ports.ContactRecord{}, errors.New("операция не используется")
}

func (f fakeContacts) Find(_ context.Context, _ ports.Querier, userID int64) (ports.ContactRecord, error) {
	email, ok := f.emails[userID]
	if !ok {
		return ports.ContactRecord{}, fmt.Errorf("%w: контакт", ports.ErrNotFound)
	}
	return ports.ContactRecord{UserID: userID, Email: email, Locale: "ru"}, nil
}

// fakeBindings отдаёт подтверждённую привязку только известным получателям.
type fakeBindings struct{ verified map[int64]bool }

func (f fakeBindings) Insert(context.Context, ports.Querier, ports.ChannelBindingRecord) (ports.ChannelBindingRecord, error) {
	return ports.ChannelBindingRecord{}, errors.New("операция не используется")
}

func (f fakeBindings) Verify(context.Context, ports.Querier, int64, time.Time) error { return nil }

func (f fakeBindings) Revoke(context.Context, ports.Querier, int64, time.Time) error { return nil }

func (f fakeBindings) FindActive(_ context.Context, _ ports.Querier, userID int64, channel domain.Channel) (ports.ChannelBindingRecord, error) {
	if !f.verified[userID] {
		return ports.ChannelBindingRecord{}, fmt.Errorf("%w: привязка", ports.ErrNotFound)
	}
	at := time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)
	return ports.ChannelBindingRecord{UserID: userID, Channel: channel, VerifiedAt: &at}, nil
}

// ListByUser перечисляет привязки получателя — в проверках не используется.
func (f fakeBindings) ListByUser(context.Context, ports.Querier, int64) ([]ports.ChannelBindingRecord, error) {
	return nil, errors.New("операция не используется")
}

// fakeTokens отдаёт действующие токены устройств известным получателям.
type fakeTokens struct {
	active map[int64][]domain.DeviceToken
}

func (f fakeTokens) Upsert(context.Context, ports.Querier, domain.DeviceToken) (domain.DeviceToken, bool, error) {
	return domain.DeviceToken{}, false, errors.New("операция не используется")
}

func (f fakeTokens) RevokeByToken(context.Context, ports.Querier, string, time.Time) (domain.DeviceToken, bool, error) {
	return domain.DeviceToken{}, false, errors.New("операция не используется")
}

func (f fakeTokens) RevokeByID(context.Context, ports.Querier, int64, time.Time) (domain.DeviceToken, bool, error) {
	return domain.DeviceToken{}, false, errors.New("операция не используется")
}

func (f fakeTokens) ListActive(_ context.Context, _ ports.Querier, userID domain.RecipientID) ([]domain.DeviceToken, error) {
	return f.active[userID.Int64()], nil
}

// testRules собирает правила проверки настроек.
func testRules(t *testing.T) domain.PreferenceRules {
	t.Helper()

	rules, err := domain.NewPreferenceRules(map[domain.RecipientRole][]domain.EventType{
		domain.RecipientRoleSender: {
			domain.EventTypeOrderCreated, domain.EventTypeOrderAssigned,
			domain.EventTypeOrderDelivered, domain.EventTypeOrderCancelled,
		},
		domain.RecipientRoleCourier: {domain.EventTypeOrderAssigned, domain.EventTypeOrderCancelled},
	}, []domain.EventType{domain.EventTypeOrderDelivered})
	if err != nil {
		t.Fatalf("не удалось собрать правила: %v", err)
	}

	return rules
}

// newTestService собирает сценарий настроек на памяти.
func newTestService(t *testing.T) (*Service, *memoryPreferences, *memoryTransactions) {
	t.Helper()

	repository := newMemoryPreferences()
	transactions := &memoryTransactions{}

	return &Service{
		Transactions:  transactions,
		Queries:       nil,
		Preferences:   repository,
		Policy:        domain.DefaultPolicy(),
		Rules:         testRules(t),
		Enabled:       domain.NewChannelSet(domain.ChannelEmail, domain.ChannelPush, domain.ChannelTelegram),
		DefaultLocale: domain.DefaultLocale(),
	}, repository, transactions
}

func TestServiceEffectiveUsesMatrixAndSavedRows(t *testing.T) {
	t.Parallel()

	service, repository, _ := newTestService(t)

	quietHours, err := domain.NewQuietHours("22:00", "08:00", "Europe/Moscow")
	if err != nil {
		t.Fatalf("не удалось создать окно: %v", err)
	}

	repository.rows[domain.EventTypeOrderCreated] = domain.Preference{
		RecipientID: domain.RecipientID(10),
		EventType:   domain.EventTypeOrderCreated,
		Channels:    []domain.Channel{domain.ChannelPush, domain.ChannelEmail},
		QuietHours:  &quietHours,
		Locale:      domain.LocaleRU,
	}
	repository.rows[domain.EventTypeOrderCancelled] = domain.Preference{
		RecipientID: domain.RecipientID(10),
		EventType:   domain.EventTypeOrderCancelled,
		Channels:    nil,
		Locale:      domain.LocaleRU,
	}

	preferences, err := service.Effective(context.Background(), domain.RecipientID(10), nil)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	sources := make(map[domain.EventType]domain.EffectivePreference, len(preferences))
	for _, preference := range preferences {
		sources[preference.EventType] = preference
	}

	created := sources[domain.EventTypeOrderCreated]
	if created.Source != domain.PreferenceSourceUser ||
		!slices.Equal(created.Channels, []domain.Channel{domain.ChannelPush, domain.ChannelEmail}) ||
		created.QuietHours == nil {
		t.Errorf("сохранённая настройка выдана неверно: %+v", created)
	}

	cancelled := sources[domain.EventTypeOrderCancelled]
	if cancelled.Source != domain.PreferenceSourceEmpty || len(cancelled.Channels) != 0 {
		t.Errorf("пустой набор должен выдаваться как «не уведомлять»: %+v", cancelled)
	}

	assigned := sources[domain.EventTypeOrderAssigned]
	if assigned.Source != domain.PreferenceSourceDefault {
		t.Errorf("строка без настройки должна быть значением по умолчанию: %+v", assigned)
	}
	if !assigned.Critical == false {
		t.Error("событие назначения не критично")
	}

	delivered := sources[domain.EventTypeOrderDelivered]
	if !delivered.Critical || !slices.Equal(delivered.Channels, []domain.Channel{domain.ChannelEmail, domain.ChannelPush}) {
		t.Errorf("умолчание критичного события неверно: %+v", delivered)
	}

	// Роль сужает выдачу до типов событий курьера.
	courier := domain.RecipientRoleCourier
	only := func() []domain.EffectivePreference {
		rows, err := service.Effective(context.Background(), domain.RecipientID(10), &courier)
		if err != nil {
			t.Fatalf("неожиданная ошибка: %v", err)
		}
		return rows
	}()
	if len(only) != 2 {
		t.Errorf("набор роли курьера = %d строк, ожидалось 2", len(only))
	}
}

func TestServiceSaveValidatesWholeSet(t *testing.T) {
	t.Parallel()

	service, repository, transactions := newTestService(t)

	rows := []domain.PreferenceRequest{
		{EventType: domain.EventTypeOrderCreated, Channels: []domain.Channel{domain.ChannelPush}},
		{EventType: domain.EventTypeOrderCreated, Channels: []domain.Channel{"sms"}},
	}

	_, err := service.Save(context.Background(), domain.RecipientID(10), rows, nil)
	if err == nil {
		t.Fatal("набор с ошибкой в последней строке должен отклоняться")
	}
	if repository.saved != 0 {
		t.Errorf("сохранено строк %d, ожидалось 0", repository.saved)
	}
	if transactions.tx != nil {
		t.Error("транзакция не должна открываться при ошибке проверки")
	}

	var problems *domain.PreferenceProblems
	if !errors.As(err, &problems) || !problems.Has(domain.ErrorCodePreferenceInvalidChannel) {
		t.Errorf("ожидалась причина недопустимого канала, получено %v", err)
	}
}

func TestServiceSaveAndReset(t *testing.T) {
	t.Parallel()

	service, repository, _ := newTestService(t)

	rows := []domain.PreferenceRequest{
		{EventType: domain.EventTypeOrderCreated, Channels: []domain.Channel{domain.ChannelEmail}},
		{EventType: domain.EventTypeOrderAssigned, Channels: nil},
	}

	preferences, err := service.Save(context.Background(), domain.RecipientID(10), rows, nil)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(preferences) == 0 {
		t.Fatal("после сохранения должны вернуться действующие настройки")
	}
	if repository.saved != 2 {
		t.Errorf("сохранено строк %d, ожидалось 2", repository.saved)
	}

	// Повторное сохранение того же набора строк не создаёт вторую строку.
	if _, err := service.Save(context.Background(), domain.RecipientID(10), rows, nil); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(repository.rows) != 2 {
		t.Errorf("строк настроек %d, ожидалось 2", len(repository.rows))
	}

	if _, err := service.Save(context.Background(), domain.RecipientID(10), []domain.PreferenceRequest{
		{EventType: domain.EventTypeOrderCreated, Reset: true},
	}, nil); err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if _, ok := repository.rows[domain.EventTypeOrderCreated]; ok {
		t.Error("сброс должен удалять строку настройки")
	}
}

func TestResolverResolve(t *testing.T) {
	t.Parallel()

	rule := testRules(t)
	preferences := newMemoryPreferences()
	enabled := domain.NewChannelSet(domain.ChannelEmail, domain.ChannelPush, domain.ChannelTelegram)
	resolver := &Resolver{
		Preferences: preferences,
		Policy:      domain.DefaultPolicy(),
		Enabled:     enabled,
		Availability: Availability{
			Contacts: fakeContacts{emails: map[int64]string{10: "sender@example.test"}},
			Bindings: fakeBindings{verified: map[int64]bool{10: true}},
			Tokens:   fakeTokens{active: map[int64][]domain.DeviceToken{10: {{Token: "device-token-abcdefghij"}}}},
			Enabled:  enabled,
		},
		Priority: []domain.Channel{domain.ChannelPush, domain.ChannelTelegram, domain.ChannelEmail},
	}
	ctx := context.Background()

	// Строки нет — работает матрица, email последний.
	resolved, err := resolver.Resolve(ctx, nil, domain.RecipientID(10), domain.EventTypeOrderDelivered, domain.RecipientRoleSender, false)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if !slices.Equal(resolved.Channels(), []domain.Channel{domain.ChannelPush, domain.ChannelEmail}) {
		t.Errorf("каналы матрицы = %v", resolved.Channels())
	}

	// Сохранённая настройка расширяет набор: telegram доступен по привязке.
	preferences.rows[domain.EventTypeOrderCreated] = domain.Preference{
		RecipientID: domain.RecipientID(10),
		EventType:   domain.EventTypeOrderCreated,
		Channels:    []domain.Channel{domain.ChannelTelegram, domain.ChannelEmail},
		Locale:      domain.LocaleRU,
	}
	resolved, err = resolver.Resolve(ctx, nil, domain.RecipientID(10), domain.EventTypeOrderCreated, domain.RecipientRoleSender, false)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if !slices.Equal(resolved.Channels(), []domain.Channel{domain.ChannelTelegram, domain.ChannelEmail}) {
		t.Errorf("каналы настройки = %v", resolved.Channels())
	}

	// Пустой набор получателя — «не уведомлять».
	preferences.rows[domain.EventTypeOrderAssigned] = domain.Preference{
		RecipientID: domain.RecipientID(10),
		EventType:   domain.EventTypeOrderAssigned,
		Locale:      domain.LocaleRU,
	}
	resolved, err = resolver.Resolve(ctx, nil, domain.RecipientID(10), domain.EventTypeOrderAssigned, domain.RecipientRoleSender, false)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if !resolved.DisabledByUser() {
		t.Error("пустой набор должен означать «не уведомлять»")
	}

	// Каналы выбраны, но контакта и привязки нет — недоступны заранее.
	resolved, err = resolver.Resolve(ctx, nil, domain.RecipientID(20), domain.EventTypeOrderCreated, domain.RecipientRoleSender, false)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	channel, ok := resolved.UnavailableChannel()
	code, codeOK := resolved.UnavailableCode()
	if !resolved.Empty() || !ok || channel != domain.ChannelEmail || !codeOK || code != domain.ErrorCodeChannelUnavailable {
		t.Errorf("недоступный набор = %v/%v/%v", resolved.Channels(), channel, code)
	}

	// Выключенный в окружении канал отбрасывается без ошибки: матрица
	// события назначения состоит из push, который в этом окружении выключен.
	offResolver := *resolver
	offResolver.Enabled = domain.NewChannelSet(domain.ChannelEmail)
	offResolver.Availability.Enabled = offResolver.Enabled
	resolved, err = offResolver.Resolve(ctx, nil, domain.RecipientID(10), domain.EventTypeOrderAssigned, domain.RecipientRoleSender, false)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if !resolved.Empty() {
		t.Errorf("выключенный канал не отброшен: %v", resolved.Channels())
	}

	_ = rule
}

func TestResolverNextChannel(t *testing.T) {
	t.Parallel()

	enabled := domain.NewChannelSet(domain.ChannelEmail, domain.ChannelPush)
	resolver := &Resolver{
		Availability: Availability{
			Contacts: fakeContacts{emails: map[int64]string{10: "sender@example.test"}},
			Bindings: fakeBindings{},
			Tokens:   fakeTokens{active: map[int64][]domain.DeviceToken{10: {{Token: "device-token-abcdefghij"}}}},
			Enabled:  enabled,
		},
		Priority: []domain.Channel{domain.ChannelPush, domain.ChannelTelegram, domain.ChannelEmail},
	}
	ctx := context.Background()

	notification, err := domain.NewNotification(domain.NotificationInput{
		EventID:      domain.EventID("4f9c4a2e-6b1d-4a3f-9c1e-2b3d4e5f6a7b"),
		EventType:    domain.EventTypeOrderCancelled,
		OrderID:      domain.OrderID("101"),
		TrackingCode: domain.TrackingCode("TRK-101"),
		RecipientID:  domain.RecipientID(10),
		Role:         domain.RecipientRoleSender,
		Channel:      domain.ChannelPush,
		Template:     domain.TemplateOrderCancelledPush,
	})
	if err != nil {
		t.Fatalf("не удалось создать уведомление: %v", err)
	}

	channel, ok, err := resolver.NextChannel(ctx, nil, notification)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if !ok || channel != domain.ChannelEmail {
		t.Errorf("следующий канал = %q/%v, ожидался email", channel, ok)
	}

	// Email — конец цепочки.
	emailNotification := notification
	emailNotification.Channel = domain.ChannelEmail
	if _, ok, err := resolver.NextChannel(ctx, nil, emailNotification); err != nil || ok {
		t.Errorf("после email замещения нет: %v", err)
	}
}

func TestChainOrder(t *testing.T) {
	t.Parallel()

	resolver := &Resolver{Priority: []domain.Channel{domain.ChannelPush, domain.ChannelEmail, domain.ChannelPush}}
	if got := resolver.Chain(); !slices.Equal(got, []domain.Channel{domain.ChannelPush, domain.ChannelEmail}) {
		t.Errorf("цепочка каналов = %v", got)
	}
}
