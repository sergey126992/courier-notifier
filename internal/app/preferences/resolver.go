package preferences

import (
	"context"
	"errors"
	"slices"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Resolver подбирает каналы получателя с учётом настроек, доступности и приоритета.
type Resolver struct {
	// Preferences — сохранённые настройки получателя.
	Preferences ports.PreferenceRepository
	// Policy — матрица каналов: значение по умолчанию.
	Policy domain.Policy
	// Enabled — каналы, включённые в окружении.
	Enabled domain.ChannelSet
	// Availability — заранее известная доступность каналов.
	Availability Availability
	// Priority — порядок каналов цепочки; email всегда последний.
	Priority []domain.Channel
}

// Resolve возвращает каналы получателя для пары «событие — роль».
//
// Сохранённая настройка авторитетна: её пустой набор означает «не уведомлять».
// Без настройки работают каналы матрицы для роли. Выключенные и недоступные
// заранее каналы отбрасываются без ошибки, итог упорядочивается по приоритету.
func (r *Resolver) Resolve(ctx context.Context, q ports.Querier, recipientID domain.RecipientID, eventType domain.EventType, role domain.RecipientRole, hasAssignment bool) (domain.ResolvedChannels, error) {
	saved, err := r.Preferences.Find(ctx, q, recipientID, eventType)
	if err != nil && !errors.Is(err, ports.ErrNotFound) {
		return domain.ResolvedChannels{}, err
	}

	if err == nil {
		if len(saved.Channels) == 0 {
			// Получатель задал пустой набор: ни строки, ни обратного события.
			return domain.ChannelsDisabledByUser(), nil
		}

		selected := make([]domain.Channel, 0, len(saved.Channels))
		for _, channel := range saved.Channels {
			if r.Enabled.Contains(channel) {
				selected = append(selected, channel)
			}
		}

		return r.finish(ctx, q, recipientID, selected, saved.QuietHours)
	}

	matrix := r.Policy.Channels(eventType, role, hasAssignment, r.Enabled)
	if len(matrix) == 0 {
		return domain.NoChannels(), nil
	}

	return r.finish(ctx, q, recipientID, matrix, nil)
}

// NextChannel возвращает следующий доступный канал цепочки после текущего.
//
// Канал без шаблона для события и канал, недоступный заранее, пропускаются:
// замещение имеет смысл только там, где сообщение действительно уйдёт.
func (r *Resolver) NextChannel(ctx context.Context, q ports.Querier, notification domain.Notification) (domain.Channel, bool, error) {
	started := false

	for _, channel := range r.Chain() {
		if !started {
			started = channel == notification.Channel
			continue
		}
		if channel == notification.Channel {
			continue
		}
		if _, err := domain.TemplateFor(notification.EventType, channel); err != nil {
			continue
		}

		available, err := r.Availability.Available(ctx, q, notification.RecipientID, channel)
		if err != nil {
			return "", false, err
		}
		if available {
			return channel, true, nil
		}
	}

	return "", false, nil
}

// Chain возвращает цепочку каналов: приоритет окружения и email последним.
func (r *Resolver) Chain() []domain.Channel {
	chain := make([]domain.Channel, 0, len(r.Priority)+1)

	for _, channel := range r.Priority {
		if channel == domain.ChannelEmail || slices.Contains(chain, channel) {
			continue
		}
		chain = append(chain, channel)
	}

	return append(chain, domain.ChannelEmail)
}

// finish применяет доступность и порядок к выбранным каналам.
func (r *Resolver) finish(ctx context.Context, q ports.Querier, recipientID domain.RecipientID, selected []domain.Channel, quietHours *domain.QuietHours) (domain.ResolvedChannels, error) {
	if len(selected) == 0 {
		// Все выбранные каналы выключены в окружении: строка отказа не нужна.
		return domain.ChannelsUnavailable("", domain.ErrorCodeChannelUnavailable), nil
	}

	available, err := r.Availability.Filter(ctx, q, recipientID, selected)
	if err != nil {
		return domain.ResolvedChannels{}, err
	}
	if len(available) == 0 {
		// Каналы выбраны, но ни один недоступен: строка отказа по верхнему каналу.
		return domain.ChannelsUnavailable(selected[0], domain.ErrorCodeChannelUnavailable), nil
	}

	return domain.AvailableChannels(domain.OrderChannels(available, r.Priority), quietHours), nil
}
