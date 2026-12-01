package domain

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestPreferenceSource(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"user", "default"} {
		source, err := ParsePreferenceSource(value)
		if err != nil || source.String() != value || !source.Valid() {
			t.Errorf("источник %q разобран неверно: %v", value, err)
		}
	}
	for _, value := range []string{"", "User", "system"} {
		if _, err := ParsePreferenceSource(value); !errors.Is(err, ErrInvalidValue) {
			t.Errorf("источник %q должен отклоняться: %v", value, err)
		}
	}
}

func TestNewPreference(t *testing.T) {
	t.Parallel()

	quietHours := mustQuietHours(t, "09:00", "18:00", "Europe/Moscow")
	enabled := DefaultEnabledChannelSet()

	preference, err := NewPreference(PreferenceInput{
		RecipientID: RecipientID(10),
		EventType:   EventTypeOrderCreated,
		Channels:    []Channel{ChannelEmail, ChannelPush, ChannelEmail},
		QuietHours:  &quietHours,
		Locale:      Locale("RU"),
	}, enabled)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if !slices.Equal(preference.Channels, []Channel{ChannelEmail, ChannelPush}) {
		t.Errorf("каналы не дедуплицированы: %v", preference.Channels)
	}
	if preference.Locale != LocaleRU || preference.Critical || preference.QuietHours == nil {
		t.Errorf("настройка заполнена неверно: %+v", preference)
	}

	critical, err := NewPreference(PreferenceInput{
		RecipientID: RecipientID(10),
		EventType:   EventTypeOrderDelivered,
		Channels:    []Channel{ChannelEmail},
	}, enabled)
	if err != nil || !critical.Critical {
		t.Fatalf("критичная настройка не создана: %v", err)
	}

	empty, err := NewPreference(PreferenceInput{
		RecipientID: RecipientID(10),
		EventType:   EventTypeOrderCreated,
		Channels:    nil,
	}, enabled)
	if err != nil || len(empty.Channels) != 0 {
		t.Fatalf("пустой набор должен означать «не уведомлять»: %v", err)
	}

	cases := []struct {
		name    string
		input   PreferenceInput
		enabled ChannelSet
		wantErr error
	}{
		{
			name:    "нулевой получатель",
			input:   PreferenceInput{EventType: EventTypeOrderCreated},
			enabled: enabled,
			wantErr: ErrInvalidValue,
		},
		{
			name:    "неизвестное событие",
			input:   PreferenceInput{RecipientID: RecipientID(10), EventType: "order.unknown"},
			enabled: enabled,
			wantErr: ErrInvalidValue,
		},
		{
			name:    "выключенный канал",
			input:   PreferenceInput{RecipientID: RecipientID(10), EventType: EventTypeOrderCreated, Channels: []Channel{ChannelTelegram}},
			enabled: enabled,
			wantErr: ErrPreferenceInvalidChannel,
		},
		{
			name:    "неизвестный канал",
			input:   PreferenceInput{RecipientID: RecipientID(10), EventType: EventTypeOrderCreated, Channels: []Channel{"sms"}},
			enabled: enabled,
			wantErr: ErrPreferenceInvalidChannel,
		},
		{
			name:    "неподдерживаемая локаль",
			input:   PreferenceInput{RecipientID: RecipientID(10), EventType: EventTypeOrderCreated, Locale: "en"},
			enabled: enabled,
			wantErr: ErrPreferenceInvalidLocale,
		},
		{
			name:    "окно не из конструктора",
			input:   PreferenceInput{RecipientID: RecipientID(10), EventType: EventTypeOrderCreated, QuietHours: &QuietHours{}},
			enabled: enabled,
			wantErr: ErrPreferenceInvalidQuietHours,
		},
		{
			name:    "критичное событие без email",
			input:   PreferenceInput{RecipientID: RecipientID(10), EventType: EventTypeOrderDelivered, Channels: []Channel{ChannelPush}},
			enabled: enabled,
			wantErr: ErrPreferenceCriticalChannel,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if _, err := NewPreference(testCase.input, testCase.enabled); !errors.Is(err, testCase.wantErr) {
				t.Errorf("ожидалась ошибка %v, получено %v", testCase.wantErr, err)
			}
		})
	}
}

func TestPreferenceDeferredUntil(t *testing.T) {
	t.Parallel()

	moscow, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatalf("нет часового пояса Europe/Moscow: %v", err)
	}
	quietHours := mustQuietHours(t, "09:00", "18:00", "Europe/Moscow")
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, moscow)

	preference := Preference{QuietHours: &quietHours}
	if _, deferred := preference.DeferredUntil(now); !deferred {
		t.Error("некритичное событие должно откладываться")
	}

	critical := Preference{QuietHours: &quietHours, Critical: true}
	if _, deferred := critical.DeferredUntil(now); deferred {
		t.Error("критичное событие не должно откладываться")
	}

	if _, deferred := (Preference{}).DeferredUntil(now); deferred {
		t.Error("настройка без окна не должна откладываться")
	}

	effective := EffectivePreference{QuietHours: &quietHours}
	if _, deferred := effective.DeferredUntil(now); !deferred {
		t.Error("эффективная настройка должна откладываться")
	}
	criticalEffective := EffectivePreference{QuietHours: &quietHours, Critical: true}
	if _, deferred := criticalEffective.DeferredUntil(now); deferred {
		t.Error("критичная эффективная настройка не должна откладываться")
	}
}

func TestResolvePreference(t *testing.T) {
	t.Parallel()

	policy := DefaultPolicy()
	enabled := DefaultEnabledChannelSet()

	defaultPreference := policy.ResolvePreference(EventTypeOrderCreated, RecipientRoleSender, false, nil, enabled)
	if defaultPreference.Source != PreferenceSourceDefault || !slices.Equal(defaultPreference.Channels, []Channel{ChannelEmail}) {
		t.Errorf("умолчание разрешено неверно: %+v", defaultPreference)
	}
	if defaultPreference.Locale != LocaleRU || defaultPreference.Critical {
		t.Errorf("локаль или критичность умолчания неверны: %+v", defaultPreference)
	}

	quietHours := mustQuietHours(t, "09:00", "18:00", "Europe/Moscow")
	userPreference, err := NewPreference(PreferenceInput{
		RecipientID: RecipientID(10),
		EventType:   EventTypeOrderDelivered,
		Channels:    []Channel{ChannelEmail},
		QuietHours:  &quietHours,
	}, enabled)
	if err != nil {
		t.Fatalf("не удалось создать настройку: %v", err)
	}

	resolved := policy.ResolvePreference(EventTypeOrderDelivered, RecipientRoleSender, false, &userPreference, enabled)
	if resolved.Source != PreferenceSourceUser || !slices.Equal(resolved.Channels, []Channel{ChannelEmail}) || !resolved.Critical {
		t.Errorf("настройка получателя разрешена неверно: %+v", resolved)
	}

	mismatch := policy.ResolvePreference(EventTypeOrderAssigned, RecipientRoleSender, false, &userPreference, enabled)
	if mismatch.Source != PreferenceSourceDefault || !slices.Equal(mismatch.Channels, []Channel{ChannelPush}) {
		t.Errorf("чужая настройка не должна применяться: %+v", mismatch)
	}

	filtered := policy.ResolvePreference(EventTypeOrderDelivered, RecipientRoleSender, false, &userPreference, NewChannelSet())
	if len(filtered.Channels) != 0 || filtered.Source != PreferenceSourceUser {
		t.Errorf("выключенные каналы настройки не отфильтрованы: %+v", filtered)
	}

	criticalDefault := policy.ResolvePreference(EventTypeOrderFailed, RecipientRoleSender, false, nil, enabled)
	if !criticalDefault.Critical || !slices.Equal(criticalDefault.Channels, []Channel{ChannelEmail}) {
		t.Errorf("критичное умолчание неверно: %+v", criticalDefault)
	}
}
