package ports

import (
	"context"
	"errors"
	"time"
)

// Ошибки брокера и контрактов событий. Тексты безопасны: адрес брокера,
// доступ и содержимое события в них не попадают.
var (
	// ErrBrokerUnavailable — брокер недоступен.
	ErrBrokerUnavailable = errors.New("брокер недоступен")
	// ErrPublishNoRoute — у события нет маршрута: публикация не считается успешной.
	ErrPublishNoRoute = errors.New("у события нет маршрута в брокере")
	// ErrPublishNacked — брокер отрицательно подтвердил публикацию.
	ErrPublishNacked = errors.New("брокер не подтвердил публикацию")
	// ErrPublishUnconfirmed — подтверждение публикации не получено.
	ErrPublishUnconfirmed = errors.New("подтверждение публикации не получено")
	// ErrRoutingUnknown — тип события не имеет домена маршрутизации.
	ErrRoutingUnknown = errors.New("тип события не имеет домена маршрутизации")
	// ErrContractInvalid — конверт события не соответствует общей схеме.
	ErrContractInvalid = errors.New("конверт события не соответствует схеме")
	// ErrContractUnknown — тип или версия контракта неизвестны.
	ErrContractUnknown = errors.New("контракт события неизвестен")
	// ErrInvalidMessage — сообщение проверено и признано невалидным:
	// оно подтверждается без эффекта и не блокирует поток.
	ErrInvalidMessage = errors.New("сообщение невалидно")
	// ErrSkippedMessage — сообщение обработано без эффекта: повтор или
	// отсутствие правил. Подтверждается штатно.
	ErrSkippedMessage = errors.New("сообщение пропущено")
)

// Event — событие для публикации в брокер.
//
// Body — готовый JSON-конверт; совпадение с общей схемой проверяется
// до публикации.
type Event struct {
	// MessageID — идентификатор сообщения, он же event_id события.
	MessageID string
	// EventType — полный тип события в нотации dot.case.
	EventType string
	// SchemaVersion — версия конверта, например v1.
	SchemaVersion string
	// CorrelationID — сквозной идентификатор запроса.
	CorrelationID string
	// OccurredAt — момент события.
	OccurredAt time.Time
	// Body — JSON-конверт события.
	Body []byte
}

// EventPublisher публикует события в брокер.
//
// Успех означает, что брокер подтвердил приём сообщения; возврат сообщения
// без маршрута — ошибка, а не успешная публикация.
type EventPublisher interface {
	Publish(ctx context.Context, event Event) error
}

// InboundEvent — проверенный конверт входящего события.
//
// Payload остаётся JSON-объектом: разбор полей конкретного события —
// задача сценария, а не транспорта.
type InboundEvent struct {
	// MessageID — идентификатор сообщения (он же ключ Inbox).
	MessageID string
	// EventType — полный тип события в нотации dot.case.
	EventType string
	// SchemaVersion — версия конверта.
	SchemaVersion string
	// CorrelationID — сквозной идентификатор запроса.
	CorrelationID string
	// OccurredAt — момент события.
	OccurredAt time.Time
	// Payload — JSON-объект payload конверта.
	Payload []byte
}

// EventReader проверяет конверт по общей схеме и разбирает его.
//
// Ошибка обёрнута в ErrContractInvalid или ErrContractUnknown; иные ошибки —
// инфраструктурные и означают повтор.
type EventReader interface {
	Read(ctx context.Context, body []byte) (InboundEvent, error)
}

// EnvelopeValidator проверяет конверт события по общей JSON Schema.
//
// Ошибка обёрнута в ErrContractInvalid или ErrContractUnknown: вызывающий код
// различает их кодом, а не текстом.
type EnvelopeValidator interface {
	Validate(ctx context.Context, eventType, schemaVersion string, body []byte) error
}

// Message — входящее сообщение брокера.
type Message interface {
	// MessageID — идентификатор сообщения из свойств сообщения.
	MessageID() string
	// RoutingKey — ключ маршрутизации.
	RoutingKey() string
	// Queue — очередь, из которой получено сообщение.
	Queue() string
	// Body — тело сообщения.
	Body() []byte
	// Headers — служебные заголовки сообщения.
	Headers() map[string]any
	// Attempt — номер попытки обработки, начиная с первой.
	Attempt() int
	// Redelivered — сообщение доставлено повторно.
	Redelivered() bool
	// Ack подтверждает сообщение; вызывается только после фиксации эффекта.
	Ack() error
	// Nack отклоняет сообщение; requeue=false отправляет его в обмен отказов.
	Nack(requeue bool) error
}

// MessageHandler обрабатывает одно сообщение.
//
// nil означает, что эффект зафиксирован и сообщение можно подтверждать.
// Ошибка оставляет сообщение неподтверждённым: потребитель решает, вернуть
// его в очередь или отправить в обмен отказов по счётчику попыток.
type MessageHandler func(ctx context.Context, message Message) error

// ConsumeResult — итог обработки пачки сообщений.
type ConsumeResult struct {
	// Received — сообщений получено.
	Received int
	// Processed — обработано и подтверждено.
	Processed int
	// Skipped — пропущено без эффекта и подтверждено.
	Skipped int
	// Invalid — невалидных сообщений отмечено и подтверждено.
	Invalid int
	// Returned — возвращено в очередь.
	Returned int
	// DeadLettered — отправлено в обмен отказов.
	DeadLettered int
	// Failed — подтверждение или отклонение не выполнено.
	Failed int
}

// MessageRetry возвращает сообщение в его очередь с увеличенным счётчиком
// попыток. Ack оригинала выполняет вызывающий код после успешного возврата.
type MessageRetry interface {
	Republish(ctx context.Context, message Message, attempt int) error
}

// MessageConsumer принимает сообщения потока и возвращает итог.
//
// Приём выполняется с отключённым автоматическим подтверждением и
// ограничением числа одновременно неподтверждённых сообщений.
type MessageConsumer interface {
	Consume(ctx context.Context, handler MessageHandler) (ConsumeResult, error)
}
