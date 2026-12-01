package domain

import (
	"fmt"
	"slices"
	"strings"
)

// EventType — тип входящего события заказа.
type EventType string

// Допустимые типы событий.
const (
	EventTypeOrderCreated       EventType = "order.created"
	EventTypeOrderAssigned      EventType = "order.assigned"
	EventTypeOrderPickedUp      EventType = "order.picked_up"
	EventTypeOrderDelivered     EventType = "order.delivered"
	EventTypeOrderFailed        EventType = "order.failed"
	EventTypeOrderCancelled     EventType = "order.cancelled"
	EventTypeUserContactChanged EventType = "user.contact_changed"
)

var eventTypes = []EventType{
	EventTypeOrderCreated,
	EventTypeOrderAssigned,
	EventTypeOrderPickedUp,
	EventTypeOrderDelivered,
	EventTypeOrderFailed,
	EventTypeOrderCancelled,
	EventTypeUserContactChanged,
}

// ParseEventType разбирает тип события из строки.
func ParseEventType(value string) (EventType, error) {
	eventType := EventType(value)
	if !eventType.Valid() {
		return "", fmt.Errorf("%w: тип события %q", ErrInvalidValue, value)
	}
	return eventType, nil
}

// Valid сообщает, что тип события входит в закрытый перечень.
func (e EventType) Valid() bool { return slices.Contains(eventTypes, e) }

// String возвращает строковое представление типа события.
func (e EventType) String() string { return string(e) }

// ChannelSet — набор включённых каналов доставки.
type ChannelSet map[Channel]struct{}

// NewChannelSet создаёт набор включённых каналов.
func NewChannelSet(channels ...Channel) ChannelSet {
	set := make(ChannelSet, len(channels))
	for _, channel := range channels {
		set[channel] = struct{}{}
	}
	return set
}

// Contains сообщает, что канал включён.
func (s ChannelSet) Contains(channel Channel) bool {
	_, ok := s[channel]
	return ok
}

// DefaultEnabledChannels возвращает каналы, включённые по умолчанию.
//
// Telegram выключен до появления привязок и настройки канала.
func DefaultEnabledChannels() []Channel {
	return []Channel{ChannelEmail, ChannelPush}
}

// DefaultEnabledChannelSet возвращает набор каналов по умолчанию.
func DefaultEnabledChannelSet() ChannelSet {
	return NewChannelSet(DefaultEnabledChannels()...)
}

// Locale — язык текстов уведомления.
type Locale string

// LocaleRU — поддерживаемый язык текстов.
const LocaleRU Locale = "ru"

// SupportedLocales возвращает поддерживаемые языки текстов.
func SupportedLocales() []Locale { return []Locale{LocaleRU} }

// DefaultLocale возвращает язык текстов по умолчанию.
func DefaultLocale() Locale { return LocaleRU }

// Valid сообщает, что локаль поддерживается.
func (l Locale) Valid() bool { return slices.Contains(SupportedLocales(), l) }

// String возвращает строковое представление локали.
func (l Locale) String() string { return string(l) }

// ResolveLocale выбирает локаль события или язык по умолчанию.
func ResolveLocale(raw string) Locale {
	locale := Locale(strings.ToLower(strings.TrimSpace(raw)))
	if locale.Valid() {
		return locale
	}
	return DefaultLocale()
}

// Rule — правило матрицы уведомлений: событие, роль и каналы.
type Rule struct {
	EventType          EventType
	Role               RecipientRole
	Channels           []Channel
	RequiresAssignment bool
}

// ActiveFor сообщает, применимо ли правило при известном признаке назначения.
func (r Rule) ActiveFor(hasAssignment bool) bool {
	return !r.RequiresAssignment || hasAssignment
}

// Policy — неизменяемая матрица «событие → роль → каналы».
type Policy struct {
	rules []Rule
}

// NewPolicy проверяет и создаёт политику каналов.
func NewPolicy(rules []Rule) (Policy, error) {
	for _, rule := range rules {
		if !rule.EventType.Valid() {
			return Policy{}, fmt.Errorf("%w: тип события правила %q", ErrInvalidValue, rule.EventType)
		}
		if !rule.Role.Valid() {
			return Policy{}, fmt.Errorf("%w: роль правила %q", ErrInvalidValue, rule.Role)
		}
		if len(rule.Channels) == 0 {
			return Policy{}, fmt.Errorf("%w: правило без каналов %s/%s", ErrInvalidValue, rule.EventType, rule.Role)
		}
		for _, channel := range rule.Channels {
			if !channel.Valid() {
				return Policy{}, fmt.Errorf("%w: канал правила %q", ErrInvalidValue, channel)
			}
		}
	}
	return Policy{rules: slices.Clone(rules)}, nil
}

// DefaultPolicy возвращает матрицу каналов, перенесённую без изменения поведения.
func DefaultPolicy() Policy {
	return Policy{rules: []Rule{
		{EventType: EventTypeOrderCreated, Role: RecipientRoleSender, Channels: []Channel{ChannelEmail}},
		{EventType: EventTypeOrderAssigned, Role: RecipientRoleSender, Channels: []Channel{ChannelPush}},
		{EventType: EventTypeOrderAssigned, Role: RecipientRoleCourier, Channels: []Channel{ChannelPush}},
		{EventType: EventTypeOrderPickedUp, Role: RecipientRoleSender, Channels: []Channel{ChannelEmail}},
		{EventType: EventTypeOrderDelivered, Role: RecipientRoleSender, Channels: []Channel{ChannelEmail, ChannelPush}},
		{EventType: EventTypeOrderFailed, Role: RecipientRoleSender, Channels: []Channel{ChannelEmail}},
		{EventType: EventTypeOrderCancelled, Role: RecipientRoleSender, Channels: []Channel{ChannelEmail}},
		{
			EventType:          EventTypeOrderCancelled,
			Role:               RecipientRoleCourier,
			Channels:           []Channel{ChannelPush},
			RequiresAssignment: true,
		},
	}}
}

// Rules возвращает копию правил матрицы.
func (p Policy) Rules() []Rule { return slices.Clone(p.rules) }

// RulesFor возвращает правила типа события в порядке матрицы.
func (p Policy) RulesFor(eventType EventType) []Rule {
	var rules []Rule
	for _, rule := range p.rules {
		if rule.EventType == eventType {
			rules = append(rules, rule)
		}
	}
	return rules
}

// Recipients возвращает роли получателей события с учётом назначения.
func (p Policy) Recipients(eventType EventType, hasAssignment bool) []RecipientRole {
	var roles []RecipientRole
	for _, rule := range p.rules {
		if rule.EventType != eventType || !rule.ActiveFor(hasAssignment) {
			continue
		}
		if !slices.Contains(roles, rule.Role) {
			roles = append(roles, rule.Role)
		}
	}
	return roles
}

// Channels возвращает включённые каналы для пары «событие — роль».
func (p Policy) Channels(eventType EventType, role RecipientRole, hasAssignment bool, enabled ChannelSet) []Channel {
	var result []Channel
	for _, rule := range p.rules {
		if rule.EventType != eventType || rule.Role != role || !rule.ActiveFor(hasAssignment) {
			continue
		}
		for _, channel := range rule.Channels {
			if enabled.Contains(channel) && !slices.Contains(result, channel) {
				result = append(result, channel)
			}
		}
	}
	return result
}

// DefaultChannels возвращает объединение каналов события по всем ролям матрицы.
//
// Значение используется выдачей настроек: строка без сохранённой настройки
// показывает ровно то, что применится при отправке.
func (p Policy) DefaultChannels(eventType EventType, enabled ChannelSet) []Channel {
	var result []Channel

	for _, role := range p.Recipients(eventType, true) {
		for _, channel := range p.Channels(eventType, role, true, enabled) {
			if !slices.Contains(result, channel) {
				result = append(result, channel)
			}
		}
	}

	return result
}

// Notifies сообщает, порождает ли событие хотя бы одно уведомление.
func (p Policy) Notifies(eventType EventType) bool {
	return slices.ContainsFunc(p.rules, func(rule Rule) bool { return rule.EventType == eventType })
}

// EventTypes возвращает типы событий с правилами в порядке матрицы.
func (p Policy) EventTypes() []EventType {
	var types []EventType
	for _, rule := range p.rules {
		if !slices.Contains(types, rule.EventType) {
			types = append(types, rule.EventType)
		}
	}
	return types
}

// IsCriticalEvent сообщает, что событие игнорирует тихие часы.
func IsCriticalEvent(eventType EventType) bool {
	return eventType == EventTypeOrderDelivered || eventType == EventTypeOrderFailed
}
