package domain

import (
	"fmt"
	"slices"
)

// Template — стабильное имя шаблона уведомления.
type Template string

// Стабильные имена шаблонов: пара «тип события — канал».
const (
	TemplateOrderCreatedEmail      Template = "order_created_email"
	TemplateOrderCreatedTelegram   Template = "order_created_telegram"
	TemplateOrderAssignedPush      Template = "order_assigned_push"
	TemplateOrderAssignedTelegram  Template = "order_assigned_telegram"
	TemplateOrderPickedUpEmail     Template = "order_picked_up_email"
	TemplateOrderPickedUpTelegram  Template = "order_picked_up_telegram"
	TemplateOrderDeliveredEmail    Template = "order_delivered_email"
	TemplateOrderDeliveredPush     Template = "order_delivered_push"
	TemplateOrderDeliveredTelegram Template = "order_delivered_telegram"
	TemplateOrderFailedEmail       Template = "order_failed_email"
	TemplateOrderFailedTelegram    Template = "order_failed_telegram"
	TemplateOrderCancelledEmail    Template = "order_cancelled_email"
	TemplateOrderCancelledPush     Template = "order_cancelled_push"
	TemplateOrderCancelledTelegram Template = "order_cancelled_telegram"
)

var templates = []Template{
	TemplateOrderCreatedEmail,
	TemplateOrderCreatedTelegram,
	TemplateOrderAssignedPush,
	TemplateOrderAssignedTelegram,
	TemplateOrderPickedUpEmail,
	TemplateOrderPickedUpTelegram,
	TemplateOrderDeliveredEmail,
	TemplateOrderDeliveredPush,
	TemplateOrderDeliveredTelegram,
	TemplateOrderFailedEmail,
	TemplateOrderFailedTelegram,
	TemplateOrderCancelledEmail,
	TemplateOrderCancelledPush,
	TemplateOrderCancelledTelegram,
}

// Valid сообщает, что шаблон входит в закрытый перечень.
func (t Template) Valid() bool { return slices.Contains(templates, t) }

// String возвращает строковое представление шаблона.
func (t Template) String() string { return string(t) }

// EventType возвращает тип события шаблона.
func (t Template) EventType() EventType {
	switch t {
	case TemplateOrderCreatedEmail, TemplateOrderCreatedTelegram:
		return EventTypeOrderCreated
	case TemplateOrderAssignedPush, TemplateOrderAssignedTelegram:
		return EventTypeOrderAssigned
	case TemplateOrderPickedUpEmail, TemplateOrderPickedUpTelegram:
		return EventTypeOrderPickedUp
	case TemplateOrderDeliveredEmail, TemplateOrderDeliveredPush, TemplateOrderDeliveredTelegram:
		return EventTypeOrderDelivered
	case TemplateOrderFailedEmail, TemplateOrderFailedTelegram:
		return EventTypeOrderFailed
	case TemplateOrderCancelledEmail, TemplateOrderCancelledPush, TemplateOrderCancelledTelegram:
		return EventTypeOrderCancelled
	default:
		return ""
	}
}

// Channel возвращает канал шаблона.
func (t Template) Channel() Channel {
	switch t {
	case TemplateOrderCreatedEmail, TemplateOrderPickedUpEmail, TemplateOrderDeliveredEmail,
		TemplateOrderFailedEmail, TemplateOrderCancelledEmail:
		return ChannelEmail
	case TemplateOrderAssignedPush, TemplateOrderDeliveredPush, TemplateOrderCancelledPush:
		return ChannelPush
	case TemplateOrderCreatedTelegram, TemplateOrderAssignedTelegram, TemplateOrderPickedUpTelegram,
		TemplateOrderDeliveredTelegram, TemplateOrderFailedTelegram, TemplateOrderCancelledTelegram:
		return ChannelTelegram
	default:
		return ""
	}
}

// TemplateFor выбирает шаблон пары «событие — канал».
func TemplateFor(eventType EventType, channel Channel) (Template, error) {
	for _, template := range templates {
		if template.EventType() == eventType && template.Channel() == channel {
			return template, nil
		}
	}
	return "", fmt.Errorf("%w: %s/%s", ErrTemplateNotFound, eventType, channel)
}

// HasTemplate сообщает, есть ли шаблон для пары «событие — канал».
func HasTemplate(eventType EventType, channel Channel) bool {
	_, err := TemplateFor(eventType, channel)
	return err == nil
}
