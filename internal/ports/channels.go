package ports

import (
	"context"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
)

// ChannelText — готовые строки сообщения канала.
//
// HTML заполняется только для email; push использует текст без разметки.
type ChannelText struct {
	// Subject — тема письма.
	Subject string
	// Body — текст сообщения.
	Body string
	// HTML — HTML-вариант тела письма.
	HTML string
}

// ChannelMessage — данные одного сообщения для канала.
//
// Персональных данных нет: адрес получателя канал читает сам в момент отправки.
type ChannelMessage struct {
	// NotificationID — строка журнала уведомлений.
	NotificationID domain.NotificationID
	// RecipientID — получатель как снимок на момент отправки.
	RecipientID domain.RecipientID
	// Role — роль получателя.
	Role domain.RecipientRole
	// Channel — канал доставки.
	Channel domain.Channel
	// Template — стабильное имя шаблона домена.
	Template domain.Template
	// OrderID — номер заказа для текста.
	OrderID domain.OrderID
	// TrackingCode — код для ссылки трекинга.
	TrackingCode domain.TrackingCode
	// EventType — тип события для строки статуса.
	EventType domain.EventType
	// CorrelationID — сквозной идентификатор запроса.
	CorrelationID string
}

// TextProvider собирает текст сообщения для локали получателя.
//
// Канал передаёт локаль, которую знает сам (для email — локаль контакта);
// сборщик текста заменяет неподдерживаемую локаль языком по умолчанию.
type TextProvider func(locale domain.Locale) (ChannelText, error)

// ChannelSender доставляет сообщение по одному каналу.
//
// Ошибки — типизированные ошибки домена: бизнес-причина не повторяется,
// инфраструктурный сбой повторяется по расписанию.
type ChannelSender interface {
	Send(ctx context.Context, message ChannelMessage, text TextProvider) error
}

// PushRecord — запись журнала тестового push.
type PushRecord struct {
	ID             int64
	NotificationID *domain.NotificationID
	RecipientID    domain.RecipientID
	Template       domain.Template
	Body           string
	SentAt         *time.Time
	CreatedAt      time.Time
}

// PushRepository — журнал тестового push.
type PushRepository interface {
	Insert(ctx context.Context, q Querier, record PushRecord) (PushRecord, error)
	// List отдаёт страницу журнала по идентификатору вниз.
	List(ctx context.Context, q Querier, beforeID *int64, limit int) ([]PushRecord, error)
}
