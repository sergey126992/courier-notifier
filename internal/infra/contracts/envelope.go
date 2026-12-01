package contracts

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/sergey126992/courier-notifier/internal/ports"
)

// uuidPattern — формат идентификатора сообщения и события.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// envelopeHeader — служебные поля конверта, которые нужны до проверки схемы.
type envelopeHeader struct {
	MessageID     string          `json:"message_id"`
	EventType     string          `json:"event_type"`
	SchemaVersion string          `json:"schema_version"`
	CorrelationID *string         `json:"correlation_id"`
	OccurredAt    string          `json:"occurred_at"`
	Payload       json.RawMessage `json:"payload"`
}

// Read проверяет конверт по общей схеме и разбирает его в типизированное событие.
//
// Сначала выбирается схема по типу и версии: неизвестная пара — ErrContractUnknown.
// Затем схема проверяет обязательные поля и форматы: нарушение — ErrContractInvalid.
// Текст ошибки называет только тип и версию: содержимое события не печатается.
func (v *Validator) Read(ctx context.Context, body []byte) (ports.InboundEvent, error) {
	if err := ctx.Err(); err != nil {
		return ports.InboundEvent{}, err
	}

	var header envelopeHeader
	if err := json.Unmarshal(body, &header); err != nil {
		return ports.InboundEvent{}, fmt.Errorf("%w: тело не является JSON-объектом", ports.ErrContractInvalid)
	}
	if header.EventType == "" || header.SchemaVersion == "" {
		return ports.InboundEvent{}, fmt.Errorf("%w: не заданы тип события или версия конверта", ports.ErrContractInvalid)
	}

	if err := v.Validate(ctx, header.EventType, header.SchemaVersion, body); err != nil {
		return ports.InboundEvent{}, err
	}

	event, err := decodeHeader(header)
	if err != nil {
		return ports.InboundEvent{}, err
	}
	return event, nil
}

// decodeHeader разбирает служебные поля после успешной проверки схемы.
func decodeHeader(header envelopeHeader) (ports.InboundEvent, error) {
	if !uuidPattern.MatchString(header.MessageID) {
		return ports.InboundEvent{}, fmt.Errorf("%w: тип %q, версия %q: идентификатор сообщения", ports.ErrContractInvalid, header.EventType, header.SchemaVersion)
	}
	if len(header.Payload) == 0 || string(header.Payload) == "null" {
		return ports.InboundEvent{}, fmt.Errorf("%w: тип %q, версия %q: нет payload", ports.ErrContractInvalid, header.EventType, header.SchemaVersion)
	}

	occurredAt, err := time.Parse(time.RFC3339, header.OccurredAt)
	if err != nil {
		return ports.InboundEvent{}, fmt.Errorf("%w: тип %q, версия %q: момент события", ports.ErrContractInvalid, header.EventType, header.SchemaVersion)
	}

	correlationID := ""
	if header.CorrelationID != nil {
		correlationID = *header.CorrelationID
	}

	return ports.InboundEvent{
		MessageID:     header.MessageID,
		EventType:     header.EventType,
		SchemaVersion: header.SchemaVersion,
		CorrelationID: correlationID,
		OccurredAt:    occurredAt,
		Payload:       header.Payload,
	}, nil
}
