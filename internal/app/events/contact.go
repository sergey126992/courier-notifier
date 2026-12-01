package events

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/sergey126992/courier-notifier/internal/app"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// contactPayload — поля события контакта получателя.
//
// Событие содержит персональные данные: значения не попадают ни в журнал,
// ни в текст ошибки.
type contactPayload struct {
	EventID string `json:"event_id"`
	UserID  int64  `json:"user_id"`
	Email   string `json:"email"`
	Locale  string `json:"locale"`
}

// ContactOptions — зависимости сценария события контактов.
type ContactOptions struct {
	Transactions ports.TxBeginner
	Contacts     ports.ContactRepository
	Inbox        ports.InboxRepository
	Clock        ports.Clock
	ConsumerName string
	Stream       string
}

// ContactProcessor обновляет контакт получателя по событию.
type ContactProcessor struct {
	transactions ports.TxBeginner
	contacts     ports.ContactRepository
	inbox        ports.InboxRepository
	clock        ports.Clock
	consumerName string
	stream       string
}

// NewContactProcessor собирает сценарий события контактов.
func NewContactProcessor(options ContactOptions) *ContactProcessor {
	return &ContactProcessor{
		transactions: options.Transactions,
		contacts:     options.Contacts,
		inbox:        options.Inbox,
		clock:        options.Clock,
		consumerName: options.ConsumerName,
		stream:       options.Stream,
	}
}

// Process обновляет контакт в одной транзакции с отметкой Inbox.
func (p *ContactProcessor) Process(ctx context.Context, event ports.InboundEvent) (Result, error) {
	result := Result{Status: domain.InboxStatusProcessed}

	err := app.WithinTransaction(ctx, p.transactions, func(ctx context.Context, tx ports.Tx) error {
		now := p.clock.Now()

		registered, err := p.inbox.Register(ctx, tx, event.MessageID, p.consumerName, p.stream, now)
		if err != nil {
			return err
		}
		if !registered {
			result.Status = domain.InboxStatusSkipped
			result.ErrorCode = CodeDuplicate
			return nil
		}

		payload, err := parseContactPayload(event.Payload)
		if err != nil {
			result.Status = domain.InboxStatusInvalid
			result.ErrorCode = CodePayload
			return p.inbox.Mark(ctx, tx, event.MessageID, p.consumerName, result.Status, result.ErrorCode, now)
		}

		sourceEventID := payload.EventID
		if _, err := p.contacts.Upsert(ctx, tx, ports.ContactRecord{
			UserID:        payload.UserID,
			Email:         payload.Email,
			Locale:        domain.ResolveLocale(payload.Locale).String(),
			SourceEventID: &sourceEventID,
		}); err != nil {
			return err
		}

		return p.inbox.Mark(ctx, tx, event.MessageID, p.consumerName, domain.InboxStatusProcessed, "", now)
	})
	if err != nil {
		return Result{}, err
	}

	return result, nil
}

// parseContactPayload разбирает поля события контакта.
func parseContactPayload(raw []byte) (contactPayload, error) {
	var payload contactPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return contactPayload{}, err
	}
	if !uuidPattern.MatchString(payload.EventID) || payload.UserID <= 0 || !looksLikeEmail(payload.Email) {
		return contactPayload{}, errors.New("поля события контакта")
	}
	return payload, nil
}

// looksLikeEmail проверяет минимальную форму адреса без его раскрытия.
func looksLikeEmail(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 320 {
		return false
	}
	at := strings.LastIndex(value, "@")
	return at > 0 && at < len(value)-1 && !strings.ContainsAny(value, " \t\r\n")
}
