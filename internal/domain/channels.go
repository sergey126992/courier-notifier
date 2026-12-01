package domain

import "slices"

// ResolvedChannels — каналы получателя после применения настроек и доступности.
//
// Значение различает четыре исхода, которые сценарий события обрабатывает
// по-разному: каналы есть, получатель отключил событие, каналы выбраны,
// но ни один недоступен заранее, и выбирать нечего.
type ResolvedChannels struct {
	channels    []Channel
	quietHours  *QuietHours
	unavailable Channel
	reason      ErrorCode
	disabled    bool
}

// AvailableChannels создаёт итог с доступными каналами в порядке приоритета.
func AvailableChannels(channels []Channel, quietHours *QuietHours) ResolvedChannels {
	return ResolvedChannels{channels: slices.Clone(channels), quietHours: quietHours}
}

// ChannelsDisabledByUser создаёт итог «получатель отключил тип события».
//
// Пустой набор каналов в сохранённой настройке означает «не уведомлять»:
// ни строки журнала, ни обратного события не появляется.
func ChannelsDisabledByUser() ResolvedChannels {
	return ResolvedChannels{disabled: true}
}

// ChannelsUnavailable создаёт итог «каналы выбраны, но все недоступны».
//
// Канал — верхний по приоритету из выбранных: строка отказа создаётся по нему.
func ChannelsUnavailable(channel Channel, code ErrorCode) ResolvedChannels {
	return ResolvedChannels{unavailable: channel, reason: code}
}

// NoChannels создаёт итог «выбирать нечего»: матрица роли пуста.
func NoChannels() ResolvedChannels { return ResolvedChannels{} }

// Channels возвращает доступные каналы в порядке приоритета.
func (r ResolvedChannels) Channels() []Channel { return slices.Clone(r.channels) }

// QuietHours возвращает окно тихих часов получателя; nil — окна нет.
func (r ResolvedChannels) QuietHours() *QuietHours { return r.quietHours }

// DisabledByUser сообщает, что получатель отключил событие.
func (r ResolvedChannels) DisabledByUser() bool { return r.disabled }

// Empty сообщает, что доступных каналов нет.
func (r ResolvedChannels) Empty() bool { return len(r.channels) == 0 }

// UnavailableChannel возвращает канал верхнего приоритета пустой цепочки.
func (r ResolvedChannels) UnavailableChannel() (Channel, bool) {
	return r.unavailable, r.unavailable != "" && r.reason != ""
}

// UnavailableCode возвращает код причины недоступности всей цепочки.
func (r ResolvedChannels) UnavailableCode() (ErrorCode, bool) {
	return r.reason, r.reason != ""
}

// OrderChannels упорядочивает каналы по приоритету окружения.
//
// Email всегда последний, даже если попал в приоритет: письмо — резервный
// канал доставки. Каналы вне приоритета сохраняют исходный порядок и идут
// после заданных, но до email.
func OrderChannels(channels, priority []Channel) []Channel {
	ordered := make([]Channel, 0, len(channels))

	for _, channel := range priority {
		if channel == ChannelEmail {
			continue
		}
		if slices.Contains(channels, channel) && !slices.Contains(ordered, channel) {
			ordered = append(ordered, channel)
		}
	}

	for _, channel := range channels {
		if channel == ChannelEmail {
			continue
		}
		if !slices.Contains(ordered, channel) {
			ordered = append(ordered, channel)
		}
	}

	if slices.Contains(channels, ChannelEmail) {
		ordered = append(ordered, ChannelEmail)
	}

	return ordered
}
