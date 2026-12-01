package contracts_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sergey126992/courier-notifier/internal/ports"
)

func TestReadReturnsTypedEnvelope(t *testing.T) {
	t.Parallel()

	validator := newValidator(t)

	event, err := validator.Read(context.Background(), []byte(validEnvelope))
	if err != nil {
		t.Fatalf("конверт не разобран: %v", err)
	}

	if event.MessageID != "8f14e45f-ceea-467f-a1b1-3f2a1f6b8b11" {
		t.Errorf("идентификатор сообщения = %q", event.MessageID)
	}
	if event.EventType != "order.created" || event.SchemaVersion != "v1" {
		t.Errorf("тип/версия = %q/%q", event.EventType, event.SchemaVersion)
	}
	if event.CorrelationID != "req-0123456789abcdef" {
		t.Errorf("сквозной идентификатор = %q", event.CorrelationID)
	}
	if event.OccurredAt.IsZero() {
		t.Error("момент события не разобран")
	}
	if !strings.Contains(string(event.Payload), "KRG-2026-000042") {
		t.Errorf("payload не разобран: %s", event.Payload)
	}
}

func TestReadRejectsBrokenEnvelope(t *testing.T) {
	t.Parallel()

	validator := newValidator(t)

	cases := []struct {
		name string
		body string
		want error
	}{
		{
			name: "не JSON",
			body: "{",
			want: ports.ErrContractInvalid,
		},
		{
			name: "нет идентификатора сообщения",
			body: strings.Replace(validEnvelope, `"message_id": "8f14e45f-ceea-467f-a1b1-3f2a1f6b8b11",`, "", 1),
			want: ports.ErrContractInvalid,
		},
		{
			name: "идентификатор не UUID",
			body: strings.Replace(validEnvelope, `"message_id": "8f14e45f-ceea-467f-a1b1-3f2a1f6b8b11"`, `"message_id": "не-uuid"`, 1),
			want: ports.ErrContractInvalid,
		},
		{
			name: "неизвестная версия",
			body: strings.Replace(validEnvelope, `"schema_version": "v1"`, `"schema_version": "v2"`, 1),
			want: ports.ErrContractUnknown,
		},
		{
			name: "неизвестный тип",
			body: strings.Replace(validEnvelope, `"event_type": "order.created"`, `"event_type": "order.unknown"`, 1),
			want: ports.ErrContractUnknown,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := validator.Read(context.Background(), []byte(testCase.body))
			if !errors.Is(err, testCase.want) {
				t.Fatalf("ожидалась %v, получено: %v", testCase.want, err)
			}
			if strings.Contains(err.Error(), "KRG-2026") {
				t.Errorf("содержимое события попало в ошибку: %v", err)
			}
		})
	}
}
