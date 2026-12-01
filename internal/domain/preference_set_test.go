package domain

import (
	"errors"
	"slices"
	"testing"
)

// testPreferenceRules собирает правила проверки набора для тестов.
func testPreferenceRules(t *testing.T) PreferenceRules {
	t.Helper()

	rules, err := NewPreferenceRules(map[RecipientRole][]EventType{
		RecipientRoleSender:  {EventTypeOrderCreated, EventTypeOrderDelivered, EventTypeOrderAssigned},
		RecipientRoleCourier: {EventTypeOrderAssigned, EventTypeOrderCancelled},
	}, []EventType{EventTypeOrderDelivered})
	if err != nil {
		t.Fatalf("не удалось собрать правила: %v", err)
	}

	return rules
}

func TestPreferenceRules(t *testing.T) {
	t.Parallel()

	rules := testPreferenceRules(t)

	if !rules.Allows(RecipientRoleCourier, EventTypeOrderCancelled) {
		t.Error("курьеру должен быть доступен тип отмены")
	}
	if rules.Allows(RecipientRoleCourier, EventTypeOrderCreated) {
		t.Error("курьеру не должен быть доступен тип создания")
	}
	if !rules.IsCritical(EventTypeOrderDelivered) || rules.IsCritical(EventTypeOrderCreated) {
		t.Error("критичность события определена неверно")
	}

	all := rules.AllEventTypes()
	if !slices.Contains(all, EventTypeOrderCreated) || !slices.Contains(all, EventTypeOrderCancelled) {
		t.Errorf("объединение наборов неполное: %v", all)
	}
	if slices.Contains(rules.AllowedEventTypes(RecipientRoleAdmin), EventTypeOrderCreated) {
		t.Error("у роли без набора не должно быть типов событий")
	}

	if _, err := NewPreferenceRules(map[RecipientRole][]EventType{"guest": {EventTypeOrderCreated}}, nil); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("неизвестная роль должна отклоняться: %v", err)
	}
	if _, err := NewPreferenceRules(nil, []EventType{"order.unknown"}); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("неизвестный критичный тип должен отклоняться: %v", err)
	}
}

func TestValidatePreferencesReportsEveryProblem(t *testing.T) {
	t.Parallel()

	rules := testPreferenceRules(t)
	rows := []PreferenceRequest{
		{EventType: "order.unknown"},
		{EventType: EventTypeOrderCreated, Channels: []Channel{"sms"}},
		{EventType: EventTypeOrderCreated, Locale: "en"},
		{EventType: EventTypeOrderCreated, QuietHours: &PreferenceValues{From: "9:00", To: "10:00", Timezone: "Europe/Moscow"}},
		{EventType: EventTypeOrderDelivered, Channels: []Channel{ChannelPush}},
		{EventType: EventTypeOrderCancelled, Channels: []Channel{ChannelPush}},
	}

	validated, err := ValidatePreferences(RecipientID(10), rows, rules.AllEventTypes(), rules, DefaultEnabledChannelSet())
	if validated != nil {
		t.Fatalf("набор с ошибками не должен приниматься: %v", validated)
	}

	var problems *PreferenceProblems
	if !errors.As(err, &problems) {
		t.Fatalf("ожидалась ошибка набора, получено %v", err)
	}

	// Набор проверяется целиком: в списке есть нарушения всех пяти форматов
	// и бизнес-правило критичного события, а не только первое из них.
	want := []ErrorCode{
		ErrorCodePreferenceInvalidEventType,
		ErrorCodePreferenceInvalidChannel,
		ErrorCodePreferenceInvalidLocale,
		ErrorCodePreferenceInvalidQuietHours,
		ErrorCodePreferenceCriticalChannel,
	}
	for _, code := range want {
		if !problems.Has(code) {
			t.Errorf("нет нарушения с кодом %s: %s", code, problems.Error())
		}
	}
	if len(problems.Codes()) != len(want) {
		t.Errorf("коды нарушений = %v, ожидалось %v", problems.Codes(), want)
	}

	// Тип события вне набора роли — отдельная причина.
	courierValidated, courierErr := ValidatePreferences(
		RecipientID(10),
		[]PreferenceRequest{{EventType: EventTypeOrderCreated, Channels: []Channel{ChannelEmail}}},
		rules.AllowedEventTypes(RecipientRoleCourier),
		rules,
		DefaultEnabledChannelSet(),
	)
	if courierValidated != nil {
		t.Error("набор роли с чужим типом события не должен приниматься")
	}
	var courierProblems *PreferenceProblems
	if !errors.As(courierErr, &courierProblems) || !courierProblems.Has(ErrorCodePreferenceEventTypeNotAllowed) {
		t.Errorf("ожидалась причина недоступности типа роли, получено %v", courierErr)
	}
}

func TestValidatePreferencesAcceptsSet(t *testing.T) {
	t.Parallel()

	rules := testPreferenceRules(t)
	rows := []PreferenceRequest{
		{EventType: EventTypeOrderCreated, Channels: []Channel{ChannelPush, ChannelEmail, ChannelPush}},
		{EventType: EventTypeOrderAssigned},
		{EventType: EventTypeOrderDelivered, Channels: []Channel{ChannelEmail}, Locale: " RU "},
		{EventType: EventTypeOrderCreated, Reset: true},
	}

	validated, err := ValidatePreferences(RecipientID(10), rows, rules.AllEventTypes(), rules, DefaultEnabledChannelSet())
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(validated) != len(rows) {
		t.Fatalf("проверено строк %d, ожидалось %d", len(validated), len(rows))
	}

	if !slices.Equal(validated[0].Preference.Channels, []Channel{ChannelPush, ChannelEmail}) {
		t.Errorf("каналы не дедуплицированы: %v", validated[0].Preference.Channels)
	}
	if len(validated[1].Preference.Channels) != 0 || validated[1].Preference.Critical {
		t.Error("пустой набор некритичного события должен означать «не уведомлять»")
	}
	if !validated[2].Preference.Critical || validated[2].Preference.Locale != LocaleRU {
		t.Errorf("критичное событие или локаль разобраны неверно: %+v", validated[2].Preference)
	}
	if !validated[3].Reset {
		t.Error("строка сброса должна быть помечена")
	}

	if _, err := ValidatePreferences(RecipientID(0), rows, rules.AllEventTypes(), rules, DefaultEnabledChannelSet()); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("пустой получатель должен отклоняться: %v", err)
	}
}

func TestOrderChannels(t *testing.T) {
	t.Parallel()

	priority := []Channel{ChannelPush, ChannelTelegram, ChannelEmail}

	ordered := OrderChannels([]Channel{ChannelEmail, ChannelTelegram, ChannelPush}, priority)
	if !slices.Equal(ordered, []Channel{ChannelPush, ChannelTelegram, ChannelEmail}) {
		t.Errorf("порядок каналов = %v", ordered)
	}

	// Email последний при любом приоритете, включая приоритет без него.
	ordered = OrderChannels([]Channel{ChannelEmail, ChannelPush}, []Channel{ChannelEmail, ChannelPush})
	if !slices.Equal(ordered, []Channel{ChannelPush, ChannelEmail}) {
		t.Errorf("email должен быть последним: %v", ordered)
	}

	// Канал вне приоритета не теряется и идёт до email.
	ordered = OrderChannels([]Channel{ChannelTelegram, ChannelEmail}, []Channel{ChannelPush})
	if !slices.Equal(ordered, []Channel{ChannelTelegram, ChannelEmail}) {
		t.Errorf("канал вне приоритета потерян: %v", ordered)
	}
}

func TestResolvedChannels(t *testing.T) {
	t.Parallel()

	quietHours := mustQuietHours(t, "22:00", "08:00", "Europe/Moscow")

	available := AvailableChannels([]Channel{ChannelPush, ChannelEmail}, &quietHours)
	if available.Empty() || available.DisabledByUser() {
		t.Error("доступные каналы разобраны неверно")
	}
	if !slices.Equal(available.Channels(), []Channel{ChannelPush, ChannelEmail}) || available.QuietHours() == nil {
		t.Errorf("итог доступных каналов = %+v", available)
	}
	if _, ok := available.UnavailableChannel(); ok {
		t.Error("у доступного набора нет недоступного канала")
	}

	disabled := ChannelsDisabledByUser()
	if !disabled.DisabledByUser() || !disabled.Empty() {
		t.Error("пустой набор получателя разобран неверно")
	}

	unavailable := ChannelsUnavailable(ChannelEmail, ErrorCodeChannelUnavailable)
	channel, ok := unavailable.UnavailableChannel()
	code, codeOK := unavailable.UnavailableCode()
	if !ok || channel != ChannelEmail || !codeOK || code != ErrorCodeChannelUnavailable {
		t.Error("недоступный набор разобран неверно")
	}

	if nothing := NoChannels(); !nothing.Empty() || nothing.DisabledByUser() {
		t.Error("пустая матрица разобрана неверно")
	}
	if _, ok := ChannelsUnavailable("", ErrorCodeChannelUnavailable).UnavailableChannel(); ok {
		t.Error("канал без значения не должен считаться недоступным")
	}
}

func TestParseStoredPreferenceValues(t *testing.T) {
	t.Parallel()

	channels, err := ParseStoredChannels([]byte(`["email","sms","push","email"]`))
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if !slices.Equal(channels, []Channel{ChannelEmail, ChannelPush}) {
		t.Errorf("сохранённый набор каналов = %v", channels)
	}

	if _, err := ParseStoredChannels([]byte(`{"email":true}`)); err == nil {
		t.Error("объект вместо массива должен отклоняться")
	}
	if channels, err := ParseStoredChannels(nil); err != nil || channels != nil {
		t.Errorf("пустое значение должно давать пустой набор: %v", err)
	}

	// Известная таймзона сохраняется, неизвестная заменяется значением по умолчанию.
	quietHours := QuietHoursFromStored("22:00", "08:00", "Europe/Moscow", "Europe/Moscow")
	if quietHours == nil || quietHours.Timezone() != "Europe/Moscow" {
		t.Fatalf("окно не восстановлено: %v", quietHours)
	}

	fallback := QuietHoursFromStored("22:00", "08:00", "Mars/Olympus", "Europe/Moscow")
	if fallback == nil || fallback.Timezone() != "Europe/Moscow" || fallback.From() != "22:00" {
		t.Fatalf("таймзона не заменена значением по умолчанию: %v", fallback)
	}

	if broken := QuietHoursFromStored("25:00", "08:00", "Europe/Moscow", "Europe/Moscow"); broken != nil {
		t.Errorf("недопустимое время должно давать пустое окно: %v", broken)
	}
}
