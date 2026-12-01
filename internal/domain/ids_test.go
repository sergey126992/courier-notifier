package domain

import (
	"errors"
	"testing"
)

func TestNumericIDs(t *testing.T) {
	t.Parallel()

	if id, err := NewNotificationID(42); err != nil || id.Int64() != 42 || !id.Valid() {
		t.Fatalf("идентификатор уведомления разобран неверно: %v", err)
	}
	if id, err := NewAttemptID(7); err != nil || id.Int64() != 7 || !id.Valid() {
		t.Fatalf("идентификатор попытки разобран неверно: %v", err)
	}
	if id, err := NewRecipientID(10); err != nil || id.Int64() != 10 || !id.Valid() {
		t.Fatalf("идентификатор получателя разобран неверно: %v", err)
	}
	if id, err := NewDlqID(3); err != nil || id.Int64() != 3 || !id.Valid() {
		t.Fatalf("идентификатор DLQ разобран неверно: %v", err)
	}

	if _, err := NewNotificationID(0); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("нулевой идентификатор уведомления должен отклоняться: %v", err)
	}
	if _, err := NewAttemptID(-1); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("отрицательный идентификатор попытки должен отклоняться: %v", err)
	}
	if _, err := NewRecipientID(0); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("нулевой идентификатор получателя должен отклоняться: %v", err)
	}
	if _, err := NewDlqID(-5); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("отрицательный идентификатор DLQ должен отклоняться: %v", err)
	}

	var zero NotificationID
	var zeroAttempt AttemptID
	var zeroRecipient RecipientID
	var zeroDlq DlqID
	if zero.Valid() || zeroAttempt.Valid() || zeroRecipient.Valid() || zeroDlq.Valid() {
		t.Error("нулевые значения идентификаторов признаны допустимыми")
	}
}

func TestStringIDs(t *testing.T) {
	t.Parallel()

	orderID, err := NewOrderID("  101  ")
	if err != nil || string(orderID) != "101" || !orderID.Valid() {
		t.Fatalf("идентификатор заказа разобран неверно: %v", err)
	}
	eventID, err := NewEventID(" evt-1 ")
	if err != nil || string(eventID) != "evt-1" || !eventID.Valid() {
		t.Fatalf("идентификатор события разобран неверно: %v", err)
	}
	trackingCode, err := NewTrackingCode(" TRK-1 ")
	if err != nil || string(trackingCode) != "TRK-1" || !trackingCode.Valid() {
		t.Fatalf("код отслеживания разобран неверно: %v", err)
	}

	if _, err := NewOrderID("  "); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("пустой идентификатор заказа должен отклоняться: %v", err)
	}
	if _, err := NewEventID(""); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("пустой идентификатор события должен отклоняться: %v", err)
	}
	if _, err := NewTrackingCode(" "); !errors.Is(err, ErrInvalidValue) {
		t.Errorf("пустой код отслеживания должен отклоняться: %v", err)
	}

	if OrderID("").Valid() || EventID("").Valid() || TrackingCode("").Valid() {
		t.Error("пустые строковые идентификаторы признаны допустимыми")
	}
}
