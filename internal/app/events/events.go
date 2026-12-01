// Package events содержит сценарии приёма событий: проверку конверта,
// эффект в одной транзакции с ключами Inbox и дедупликации, отметку исхода.
//
// Порядок строгий: захват ключа Inbox → захват ключа дедупликации →
// строки журнала (или upsert контакта) → отметка статуса. Подтверждение
// сообщения выполняет потребитель уже после фиксации транзакции.
package events

import (
	"context"
	"errors"
	"log/slog"
	"regexp"

	"github.com/sergey126992/courier-notifier/internal/app"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/observability"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Коды причин отметки Inbox. Значения технические и не содержат данных события.
const (
	// CodeContractInvalid — конверт не соответствует схеме.
	CodeContractInvalid = "contract-invalid"
	// CodeContractUnknown — неизвестный тип или версия контракта.
	CodeContractUnknown = "contract-unknown"
	// CodePayload — поля payload не разбираются после проверки схемы.
	CodePayload = "payload"
	// CodeEventType — тип события не входит в перечень домена.
	CodeEventType = "event-type"
	// CodeDuplicate — событие уже обработано или ключ дедупликации занят.
	CodeDuplicate = "duplicate"
	// CodeNoRules — для события нет правил уведомления.
	CodeNoRules = "no-rules"
)

// uuidPattern проверяет идентификатор перед записью в таблицы с uuid.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Result — итог применения события.
type Result struct {
	// Status — терминальное состояние обработки.
	Status domain.InboxStatus
	// ErrorCode — код причины пропуска или невалидности.
	ErrorCode string
	// Created — число созданных строк журнала.
	Created int
}

// Processor применяет проверенный конверт к данным сервиса.
type Processor interface {
	Process(ctx context.Context, event ports.InboundEvent) (Result, error)
}

// ConsumerOptions — зависимости обработчика одного потока.
type ConsumerOptions struct {
	Reader       ports.EventReader
	Processor    Processor
	Inbox        ports.InboxRepository
	Transactions ports.TxBeginner
	Clock        ports.Clock
	Logger       *slog.Logger
	ConsumerName string
	Stream       string
}

// Consumer — обработчик сообщений потока.
//
// Невалидное сообщение отмечается в Inbox и подтверждается: поток не
// останавливается из-за одного плохого события.
type Consumer struct {
	reader       ports.EventReader
	processor    Processor
	inbox        ports.InboxRepository
	transactions ports.TxBeginner
	clock        ports.Clock
	logger       *slog.Logger
	consumerName string
	stream       string
}

// NewConsumer собирает обработчик потока.
func NewConsumer(options ConsumerOptions) *Consumer {
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &Consumer{
		reader:       options.Reader,
		processor:    options.Processor,
		inbox:        options.Inbox,
		transactions: options.Transactions,
		clock:        options.Clock,
		logger:       logger,
		consumerName: options.ConsumerName,
		stream:       options.Stream,
	}
}

// Handle проверяет конверт, выполняет эффект и сообщает итог потребителю.
//
// ErrInvalidMessage и ErrSkippedMessage означают штатное подтверждение:
// невалидное событие отмечено и не блокирует поток.
func (c *Consumer) Handle(ctx context.Context, message ports.Message) error {
	event, err := c.reader.Read(ctx, message.Body())
	if err != nil {
		if errors.Is(err, ports.ErrContractInvalid) || errors.Is(err, ports.ErrContractUnknown) {
			c.markInvalid(ctx, message, contractCode(err))
			return ports.ErrInvalidMessage
		}
		return err
	}

	result, err := c.processor.Process(ctx, event)
	if err != nil {
		return err
	}

	switch result.Status {
	case domain.InboxStatusInvalid:
		return ports.ErrInvalidMessage
	case domain.InboxStatusSkipped:
		return ports.ErrSkippedMessage
	default:
		return nil
	}
}

// markInvalid фиксирует невалидное сообщение в Inbox без эффекта.
//
// Ошибка отметки не мешает подтверждению: иначе плохое сообщение крутилось бы
// в очереди. В журнал попадает только идентификатор и код причины.
func (c *Consumer) markInvalid(ctx context.Context, message ports.Message, code string) {
	messageID := message.MessageID()
	if !uuidPattern.MatchString(messageID) {
		c.logger.WarnContext(ctx, "Невалидное сообщение без идентификатора не отмечено.",
			slog.String(observability.FieldErrorCode, code))
		return
	}

	err := app.WithinTransaction(ctx, c.transactions, func(ctx context.Context, tx ports.Tx) error {
		now := c.clock.Now()
		if _, err := c.inbox.Register(ctx, tx, messageID, c.consumerName, c.stream, now); err != nil {
			return err
		}
		return c.inbox.Mark(ctx, tx, messageID, c.consumerName, domain.InboxStatusInvalid, code, now)
	})
	if err != nil {
		c.logger.WarnContext(ctx, "Невалидное сообщение не отмечено.",
			slog.String(observability.FieldEventID, messageID),
			slog.String(observability.FieldErrorCode, code))
	}
}

// contractCode переводит ошибку конверта в код причины.
func contractCode(err error) string {
	if errors.Is(err, ports.ErrContractUnknown) {
		return CodeContractUnknown
	}
	return CodeContractInvalid
}
