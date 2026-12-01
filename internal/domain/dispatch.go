package domain

import (
	"fmt"
	"slices"
)

// DispatchRules — правила отправки, которые применяет сценарий события.
//
// Наборы критичных типов событий и откладываемых каналов приходят
// из конфигурации готовыми: домен не читает окружение.
type DispatchRules struct {
	critical []EventType
	quiet    []Channel
}

// NewDispatchRules проверяет критичные типы событий и откладываемые каналы.
func NewDispatchRules(critical []EventType, quietChannels []Channel) (DispatchRules, error) {
	for _, eventType := range critical {
		if !eventType.Valid() {
			return DispatchRules{}, fmt.Errorf("%w: критичный тип события %q", ErrInvalidValue, eventType)
		}
	}

	quiet := make([]Channel, 0, len(quietChannels))
	for _, channel := range quietChannels {
		if !channel.Valid() {
			return DispatchRules{}, fmt.Errorf("%w: канал тихих часов %q", ErrInvalidValue, channel)
		}
		if channel == ChannelEmail {
			return DispatchRules{}, fmt.Errorf("%w: email не откладывается тихими часами", ErrInvalidValue)
		}
		if !slices.Contains(quiet, channel) {
			quiet = append(quiet, channel)
		}
	}

	return DispatchRules{critical: slices.Clone(critical), quiet: quiet}, nil
}

// IsCritical сообщает, что событие игнорирует окно тихих часов.
func (r DispatchRules) IsCritical(eventType EventType) bool {
	return slices.Contains(r.critical, eventType)
}

// DefersQuietHours сообщает, что отправка канала откладывается окном.
//
// Email не откладывается никогда, даже если попал в набор.
func (r DispatchRules) DefersQuietHours(channel Channel) bool {
	return channel != ChannelEmail && slices.Contains(r.quiet, channel)
}
