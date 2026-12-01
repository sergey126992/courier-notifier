package domain

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// PreferenceSource — источник эффективной настройки получателя.
type PreferenceSource string

// Допустимые источники настройки.
const (
	PreferenceSourceUser    PreferenceSource = "user"
	PreferenceSourceDefault PreferenceSource = "default"
	// PreferenceSourceEmpty — получатель задал пустой набор каналов
	// («не уведомлять»): строка есть, но уведомлений по событию не будет.
	PreferenceSourceEmpty PreferenceSource = "empty"
)

var preferenceSources = []PreferenceSource{
	PreferenceSourceUser,
	PreferenceSourceDefault,
	PreferenceSourceEmpty,
}

// ParsePreferenceSource разбирает источник настройки из строки.
func ParsePreferenceSource(value string) (PreferenceSource, error) {
	source := PreferenceSource(value)
	if !source.Valid() {
		return "", fmt.Errorf("%w: источник настройки %q", ErrInvalidValue, value)
	}
	return source, nil
}

// Valid сообщает, что источник входит в закрытый перечень.
func (s PreferenceSource) Valid() bool { return slices.Contains(preferenceSources, s) }

// String возвращает строковое представление источника.
func (s PreferenceSource) String() string { return string(s) }

// Preference — настройка получателя для типа события.
type Preference struct {
	RecipientID RecipientID
	EventType   EventType
	Channels    []Channel
	QuietHours  *QuietHours
	Locale      Locale
	Critical    bool
}

// PreferenceInput — поля настройки получателя.
type PreferenceInput struct {
	RecipientID RecipientID
	EventType   EventType
	Channels    []Channel
	QuietHours  *QuietHours
	Locale      Locale
}

// NewPreference проверяет и создаёт настройку получателя.
//
// Пустой набор каналов у некритичного события означает «не уведомлять».
func NewPreference(input PreferenceInput, enabled ChannelSet) (Preference, error) {
	if !input.RecipientID.Valid() {
		return Preference{}, fmt.Errorf("%w: идентификатор получателя", ErrInvalidValue)
	}
	if !input.EventType.Valid() {
		return Preference{}, fmt.Errorf("%w: тип события %q", ErrInvalidValue, input.EventType)
	}

	channels := make([]Channel, 0, len(input.Channels))
	for _, channel := range input.Channels {
		if !channel.Valid() || !enabled.Contains(channel) {
			return Preference{}, fmt.Errorf("%w: канал %q", ErrPreferenceInvalidChannel, channel)
		}
		if !slices.Contains(channels, channel) {
			channels = append(channels, channel)
		}
	}

	locale := DefaultLocale()
	if input.Locale != "" {
		locale = Locale(strings.ToLower(strings.TrimSpace(string(input.Locale))))
		if !locale.Valid() {
			return Preference{}, fmt.Errorf("%w: локаль %q", ErrPreferenceInvalidLocale, input.Locale)
		}
	}

	if input.QuietHours != nil && !input.QuietHours.Valid() {
		return Preference{}, fmt.Errorf("%w: окно тихих часов не создано конструктором", ErrPreferenceInvalidQuietHours)
	}

	critical := IsCriticalEvent(input.EventType)
	if critical && !slices.Contains(channels, ChannelEmail) {
		return Preference{}, fmt.Errorf("%w: событие %s", ErrPreferenceCriticalChannel, input.EventType)
	}

	return Preference{
		RecipientID: input.RecipientID,
		EventType:   input.EventType,
		Channels:    channels,
		QuietHours:  input.QuietHours,
		Locale:      locale,
		Critical:    critical,
	}, nil
}

// DeferredUntil возвращает момент отложенной отправки.
//
// Критичное событие игнорирует окно тихих часов.
func (p Preference) DeferredUntil(now time.Time) (time.Time, bool) {
	if p.Critical || p.QuietHours == nil {
		return time.Time{}, false
	}
	return p.QuietHours.DeferredUntil(now)
}

// QuietHoursFromStored восстанавливает окно тихих часов из сохранённого значения.
//
// Испорченное окно не роняет выдачу настроек: неизвестная таймзона
// заменяется таймзоной по умолчанию, а недопустимое время означает,
// что окна нет.
func QuietHoursFromStored(from, to, timezone, fallbackTimezone string) *QuietHours {
	values, err := NewQuietHours(from, to, timezone)
	if err == nil {
		return &values
	}

	if fallbackTimezone == "" {
		return nil
	}

	values, err = NewQuietHours(from, to, fallbackTimezone)
	if err != nil {
		return nil
	}

	return &values
}

// ParseStoredChannels разбирает сохранённый jsonb-набор каналов.
//
// Форма проверяется здесь, в домене; неизвестные каналы отбрасываются,
// чтобы испорченная строка не ломала выдачу настроек.
func ParseStoredChannels(raw []byte) ([]Channel, error) {
	if len(raw) == 0 {
		return nil, nil
	}

	var values []string
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, fmt.Errorf("%w: сохранённый набор каналов", ErrPreferenceInvalidChannel)
	}

	channels := make([]Channel, 0, len(values))
	for _, value := range values {
		channel := Channel(value)
		if channel.Valid() && !slices.Contains(channels, channel) {
			channels = append(channels, channel)
		}
	}

	return channels, nil
}

// EffectivePreference — итоговая настройка с пометкой источника.
type EffectivePreference struct {
	EventType  EventType
	Channels   []Channel
	Source     PreferenceSource
	QuietHours *QuietHours
	Locale     Locale
	Critical   bool
}

// DeferredUntil возвращает момент отложенной отправки эффективной настройки.
func (e EffectivePreference) DeferredUntil(now time.Time) (time.Time, bool) {
	if e.Critical || e.QuietHours == nil {
		return time.Time{}, false
	}
	return e.QuietHours.DeferredUntil(now)
}

// ResolvePreference сливает умолчание матрицы и настройку получателя.
func (p Policy) ResolvePreference(eventType EventType, role RecipientRole, hasAssignment bool, preference *Preference, enabled ChannelSet) EffectivePreference {
	if preference != nil && preference.EventType == eventType {
		channels := make([]Channel, 0, len(preference.Channels))
		for _, channel := range preference.Channels {
			if enabled.Contains(channel) {
				channels = append(channels, channel)
			}
		}
		return EffectivePreference{
			EventType:  eventType,
			Channels:   channels,
			Source:     PreferenceSourceUser,
			QuietHours: preference.QuietHours,
			Locale:     preference.Locale,
			Critical:   preference.Critical,
		}
	}

	return EffectivePreference{
		EventType: eventType,
		Channels:  p.Channels(eventType, role, hasAssignment, enabled),
		Source:    PreferenceSourceDefault,
		Locale:    DefaultLocale(),
		Critical:  IsCriticalEvent(eventType),
	}
}
