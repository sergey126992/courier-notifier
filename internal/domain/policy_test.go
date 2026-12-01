package domain

import (
	"errors"
	"slices"
	"testing"
)

func TestParseEventType(t *testing.T) {
	t.Parallel()

	for _, eventType := range eventTypes {
		parsed, err := ParseEventType(string(eventType))
		if err != nil || parsed != eventType || parsed.String() != string(eventType) {
			t.Errorf("событие %q разобрано неверно: %v", eventType, err)
		}
	}
	for _, value := range []string{"", "order.unknown", "Order.Created"} {
		if _, err := ParseEventType(value); !errors.Is(err, ErrInvalidValue) {
			t.Errorf("событие %q должно отклоняться: %v", value, err)
		}
	}
	if EventType("order.unknown").Valid() {
		t.Error("неизвестное событие признано допустимым")
	}
}

func TestDefaultPolicyMatrix(t *testing.T) {
	t.Parallel()

	policy := DefaultPolicy()
	enabled := DefaultEnabledChannelSet()

	cases := []struct {
		name          string
		eventType     EventType
		role          RecipientRole
		hasAssignment bool
		expected      []Channel
	}{
		{"created/отправитель", EventTypeOrderCreated, RecipientRoleSender, false, []Channel{ChannelEmail}},
		{"assigned/отправитель", EventTypeOrderAssigned, RecipientRoleSender, false, []Channel{ChannelPush}},
		{"assigned/курьер", EventTypeOrderAssigned, RecipientRoleCourier, false, []Channel{ChannelPush}},
		{"picked_up/отправитель", EventTypeOrderPickedUp, RecipientRoleSender, false, []Channel{ChannelEmail}},
		{"delivered/отправитель", EventTypeOrderDelivered, RecipientRoleSender, false, []Channel{ChannelEmail, ChannelPush}},
		{"failed/отправитель", EventTypeOrderFailed, RecipientRoleSender, false, []Channel{ChannelEmail}},
		{"cancelled/отправитель", EventTypeOrderCancelled, RecipientRoleSender, false, []Channel{ChannelEmail}},
		{"cancelled/курьер без назначения", EventTypeOrderCancelled, RecipientRoleCourier, false, nil},
		{"cancelled/курьер с назначением", EventTypeOrderCancelled, RecipientRoleCourier, true, []Channel{ChannelPush}},
		{"событие контактов", EventTypeUserContactChanged, RecipientRoleSender, false, nil},
		{"диспетчер", EventTypeOrderCreated, RecipientRoleDispatcher, false, nil},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			channels := policy.Channels(testCase.eventType, testCase.role, testCase.hasAssignment, enabled)
			if !slices.Equal(channels, testCase.expected) {
				t.Errorf("каналы = %v, ожидались %v", channels, testCase.expected)
			}
		})
	}
}

func TestPolicyDropsDisabledChannels(t *testing.T) {
	t.Parallel()

	policy := DefaultPolicy()
	onlyEmail := NewChannelSet(ChannelEmail)

	if channels := policy.Channels(EventTypeOrderAssigned, RecipientRoleSender, false, onlyEmail); len(channels) != 0 {
		t.Errorf("выключенный push должен исчезнуть: %v", channels)
	}
	if channels := policy.Channels(EventTypeOrderDelivered, RecipientRoleSender, false, onlyEmail); !slices.Equal(channels, []Channel{ChannelEmail}) {
		t.Errorf("остался лишний канал: %v", channels)
	}
	if channels := policy.Channels(EventTypeOrderDelivered, RecipientRoleSender, false, nil); len(channels) != 0 {
		t.Errorf("пустой набор каналов должен давать пустой результат: %v", channels)
	}
}

func TestPolicyRecipients(t *testing.T) {
	t.Parallel()

	policy := DefaultPolicy()

	if roles := policy.Recipients(EventTypeOrderCreated, false); !slices.Equal(roles, []RecipientRole{RecipientRoleSender}) {
		t.Errorf("получатели created = %v", roles)
	}
	if roles := policy.Recipients(EventTypeOrderAssigned, false); !slices.Equal(roles, []RecipientRole{RecipientRoleSender, RecipientRoleCourier}) {
		t.Errorf("получатели assigned = %v", roles)
	}
	if roles := policy.Recipients(EventTypeOrderCancelled, false); !slices.Equal(roles, []RecipientRole{RecipientRoleSender}) {
		t.Errorf("получатели cancelled без назначения = %v", roles)
	}
	if roles := policy.Recipients(EventTypeOrderCancelled, true); !slices.Equal(roles, []RecipientRole{RecipientRoleSender, RecipientRoleCourier}) {
		t.Errorf("получатели cancelled с назначением = %v", roles)
	}
	if roles := policy.Recipients(EventTypeUserContactChanged, true); len(roles) != 0 {
		t.Errorf("событие без правил не должно иметь получателей: %v", roles)
	}
}

func TestPolicyMetadata(t *testing.T) {
	t.Parallel()

	policy := DefaultPolicy()

	if !policy.Notifies(EventTypeOrderCreated) {
		t.Error("created должно порождать уведомления")
	}
	if policy.Notifies(EventTypeUserContactChanged) {
		t.Error("событие контактов не должно порождать уведомления")
	}

	expectedEventTypes := []EventType{
		EventTypeOrderCreated,
		EventTypeOrderAssigned,
		EventTypeOrderPickedUp,
		EventTypeOrderDelivered,
		EventTypeOrderFailed,
		EventTypeOrderCancelled,
	}
	if eventTypes := policy.EventTypes(); !slices.Equal(eventTypes, expectedEventTypes) {
		t.Errorf("типы событий = %v", eventTypes)
	}

	if rules := policy.RulesFor(EventTypeOrderAssigned); len(rules) != 2 {
		t.Errorf("правил assigned = %d, ожидалось 2", len(rules))
	}
	if rules := policy.RulesFor(EventTypeUserContactChanged); len(rules) != 0 {
		t.Errorf("правил события контактов = %d", len(rules))
	}

	rules := policy.Rules()
	if len(rules) != 8 {
		t.Fatalf("правил матрицы = %d, ожидалось 8", len(rules))
	}
	rules[0].Role = RecipientRoleAdmin
	if policy.Rules()[0].Role != RecipientRoleSender {
		t.Error("Rules вернул ссылку на внутренние данные политики")
	}
}

func TestNewPolicyValidation(t *testing.T) {
	t.Parallel()

	if policy, err := NewPolicy([]Rule{{EventType: EventTypeOrderCreated, Role: RecipientRoleSender, Channels: []Channel{ChannelEmail}}}); err != nil || len(policy.Rules()) != 1 {
		t.Errorf("корректная политика не создана: %v", err)
	}

	cases := [][]Rule{
		{{EventType: "order.unknown", Role: RecipientRoleSender, Channels: []Channel{ChannelEmail}}},
		{{EventType: EventTypeOrderCreated, Role: "operator", Channels: []Channel{ChannelEmail}}},
		{{EventType: EventTypeOrderCreated, Role: RecipientRoleSender}},
		{{EventType: EventTypeOrderCreated, Role: RecipientRoleSender, Channels: []Channel{"sms"}}},
	}
	for _, rules := range cases {
		if _, err := NewPolicy(rules); !errors.Is(err, ErrInvalidValue) {
			t.Errorf("некорректные правила должны отклоняться: %v", err)
		}
	}
}

func TestChannelSetAndLocales(t *testing.T) {
	t.Parallel()

	set := NewChannelSet(ChannelEmail)
	if !set.Contains(ChannelEmail) || set.Contains(ChannelPush) {
		t.Error("набор каналов работает неверно")
	}
	if !slices.Equal(DefaultEnabledChannels(), []Channel{ChannelEmail, ChannelPush}) {
		t.Errorf("каналы по умолчанию = %v", DefaultEnabledChannels())
	}

	if ResolveLocale("ru") != LocaleRU || ResolveLocale(" RU ") != LocaleRU {
		t.Error("поддерживаемая локаль не распознана")
	}
	for _, value := range []string{"", "en", "de-DE"} {
		if ResolveLocale(value) != LocaleRU {
			t.Errorf("локаль %q должна заменяться на ru", value)
		}
	}
	if !LocaleRU.Valid() || Locale("en").Valid() || LocaleRU.String() != "ru" {
		t.Error("проверка локали работает неверно")
	}
	if !slices.Equal(SupportedLocales(), []Locale{LocaleRU}) || DefaultLocale() != LocaleRU {
		t.Error("набор локалей по умолчанию неверен")
	}
}

func TestTemplates(t *testing.T) {
	t.Parallel()

	for _, template := range templates {
		if !template.Valid() || template.String() != string(template) {
			t.Errorf("шаблон %q невалиден", template)
		}
		if !template.EventType().Valid() || !template.Channel().Valid() {
			t.Errorf("шаблон %q имеет неверную пару", template)
		}
		found, err := TemplateFor(template.EventType(), template.Channel())
		if err != nil || found != template {
			t.Errorf("шаблон %q не найден: %v", template, err)
		}
		if !HasTemplate(template.EventType(), template.Channel()) {
			t.Errorf("HasTemplate ложно для %q", template)
		}
	}

	if _, err := TemplateFor(EventTypeOrderCreated, ChannelPush); !errors.Is(err, ErrTemplateNotFound) {
		t.Fatalf("ожидалась ошибка отсутствия шаблона: %v", err)
	} else {
		_, code, decision := Classify(err)
		if code != ErrorCodeTemplateNotFound || decision != DecisionFail {
			t.Errorf("классификация = %q/%q", code, decision)
		}
	}
	if HasTemplate(EventTypeOrderCreated, ChannelPush) {
		t.Error("HasTemplate не должен находить отсутствующий шаблон")
	}

	var invalid Template
	if invalid.Valid() || invalid.EventType() != "" || invalid.Channel() != "" {
		t.Error("неизвестный шаблон должен давать пустую пару")
	}
}
