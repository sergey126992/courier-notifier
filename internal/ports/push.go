package ports

import (
	"context"

	"github.com/sergey126992/courier-notifier/internal/domain"
)

// PushProviderMessage — одно сообщение push для одного токена устройства.
//
// Токен и текст не попадают в журнал: провайдер пишет только отпечаток
// токена и платформу.
type PushProviderMessage struct {
	// NotificationID — строка журнала уведомлений.
	NotificationID domain.NotificationID
	// RecipientID — получатель как снимок на момент отправки.
	RecipientID domain.RecipientID
	// Token — токен устройства, на который идёт доставка.
	Token string
	// Template — стабильное имя шаблона домена.
	Template domain.Template
	// Body — текст сообщения.
	Body string
}

// PushProvider доставляет push на один токен устройства.
//
// Ошибки — типизированные причины домена: «токен не зарегистрирован» и
// отказ провайдера ведут к замещению канала, инфраструктурный сбой —
// к повтору по расписанию.
type PushProvider interface {
	Send(ctx context.Context, message PushProviderMessage) error
}
