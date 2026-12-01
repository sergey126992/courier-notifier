// Package preferences содержит сценарии настроек получателя: действующие
// значения с пометкой источника, сохранение набора целиком, подбор каналов
// с учётом доступности и выбор следующего канала цепочки замещения.
package preferences

import (
	"context"
	"errors"

	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Availability проверяет заранее известную доступность канала получателю.
//
// Доступность означает наличие адреса доставки: контакт email, действующая
// подтверждённая привязка Telegram. Push не требует адреса: сообщение
// адресуется по идентификатору получателя, канал доступен при включении
// в окружении.
// Персональные данные наружу не отдаются — только факт доступности.
type Availability struct {
	// Contacts — контакты получателей.
	Contacts ports.ContactRepository
	// Bindings — привязки каналов.
	Bindings ports.ChannelBindingRepository
	// Tokens — токены устройств для push.
	Tokens ports.DeviceTokenRepository
	// Enabled — каналы, включённые в окружении.
	Enabled domain.ChannelSet
}

// Available сообщает, доступен ли канал получателю прямо сейчас.
func (a Availability) Available(ctx context.Context, q ports.Querier, recipientID domain.RecipientID, channel domain.Channel) (bool, error) {
	if !a.Enabled.Contains(channel) || !recipientID.Valid() {
		return false, nil
	}

	switch channel {
	case domain.ChannelEmail:
		contact, err := a.Contacts.Find(ctx, q, recipientID.Int64())
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return false, nil
			}
			return false, err
		}
		return contact.Email != "", nil

	case domain.ChannelTelegram:
		binding, err := a.Bindings.FindActive(ctx, q, recipientID.Int64(), domain.ChannelTelegram)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return false, nil
			}
			return false, err
		}
		return binding.VerifiedAt != nil, nil

	case domain.ChannelPush:
		// Нет действующего токена — канал недоступен заранее: строка push
		// не создаётся, работает замещение следующим каналом.
		if a.Tokens == nil {
			return false, nil
		}
		tokens, err := a.Tokens.ListActive(ctx, q, recipientID)
		if err != nil {
			return false, err
		}
		return len(tokens) > 0, nil

	default:
		return false, nil
	}
}

// Filter оставляет доступные каналы в исходном порядке.
func (a Availability) Filter(ctx context.Context, q ports.Querier, recipientID domain.RecipientID, channels []domain.Channel) ([]domain.Channel, error) {
	available := make([]domain.Channel, 0, len(channels))

	for _, channel := range channels {
		ok, err := a.Available(ctx, q, recipientID, channel)
		if err != nil {
			return nil, err
		}
		if ok {
			available = append(available, channel)
		}
	}

	return available, nil
}
