package amqp

import (
	amqp091 "github.com/rabbitmq/amqp091-go"
)

// message — входящее сообщение брокера.
//
// Канал хранится рядом с сообщением: подтверждение уходит в тот канал,
// из которого пришло сообщение, даже если соединение уже переподключилось.
type message struct {
	channel  *amqp091.Channel
	delivery amqp091.Delivery
	queue    string
	attempt  int
}

// newMessage оборачивает доставку брокера в термины портов.
func newMessage(channel *amqp091.Channel, delivery amqp091.Delivery, queue string) *message {
	return &message{
		channel:  channel,
		delivery: delivery,
		queue:    queue,
		attempt:  attemptFromHeaders(delivery.Headers, queue),
	}
}

// MessageID возвращает идентификатор сообщения.
func (m *message) MessageID() string {
	return m.delivery.MessageId
}

// RoutingKey возвращает ключ маршрутизации.
func (m *message) RoutingKey() string {
	return m.delivery.RoutingKey
}

// Queue возвращает очередь, из которой получено сообщение.
func (m *message) Queue() string {
	return m.queue
}

// Body возвращает тело сообщения.
func (m *message) Body() []byte {
	return m.delivery.Body
}

// Headers возвращает служебные заголовки сообщения.
func (m *message) Headers() map[string]any {
	return map[string]any(m.delivery.Headers)
}

// Attempt возвращает номер попытки обработки.
func (m *message) Attempt() int {
	return m.attempt
}

// Redelivered сообщает, что сообщение доставлено повторно.
func (m *message) Redelivered() bool {
	return m.delivery.Redelivered
}

// Ack подтверждает сообщение.
func (m *message) Ack() error {
	return m.channel.Ack(m.delivery.DeliveryTag, false)
}

// Nack отклоняет сообщение; requeue=false отправляет его в обмен отказов.
func (m *message) Nack(requeue bool) error {
	return m.channel.Nack(m.delivery.DeliveryTag, false, requeue)
}
