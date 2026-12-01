package domain

import (
	"errors"
	"testing"
)

func TestNotificationStatus(t *testing.T) {
	t.Parallel()

	cases := []struct {
		value    string
		expected NotificationStatus
		terminal bool
	}{
		{"created", NotificationStatusCreated, false},
		{"queued", NotificationStatusQueued, false},
		{"sent", NotificationStatusSent, true},
		{"error", NotificationStatusError, false},
		{"failed", NotificationStatusFailed, true},
	}

	for _, testCase := range cases {
		t.Run(testCase.value, func(t *testing.T) {
			t.Parallel()

			status, err := ParseNotificationStatus(testCase.value)
			if err != nil {
				t.Fatalf("неожиданная ошибка: %v", err)
			}
			if status != testCase.expected || status.String() != testCase.value {
				t.Errorf("получено %q, ожидалось %q", status, testCase.value)
			}
			if status.IsTerminal() != testCase.terminal {
				t.Errorf("IsTerminal(%q) = %v", status, !testCase.terminal)
			}
		})
	}

	for _, value := range []string{"", "Created", "unknown"} {
		if _, err := ParseNotificationStatus(value); !errors.Is(err, ErrInvalidValue) {
			t.Errorf("значение %q должно отклоняться: %v", value, err)
		}
	}
	if NotificationStatus("other").Valid() {
		t.Error("неизвестное состояние признано допустимым")
	}
}

func TestChannel(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"email", "push", "telegram"} {
		channel, err := ParseChannel(value)
		if err != nil {
			t.Fatalf("неожиданная ошибка для %q: %v", value, err)
		}
		if channel.String() != value || !channel.Valid() {
			t.Errorf("канал %q разобран неверно", value)
		}
	}

	for _, value := range []string{"", "Email", "sms"} {
		if _, err := ParseChannel(value); !errors.Is(err, ErrInvalidValue) {
			t.Errorf("значение %q должно отклоняться: %v", value, err)
		}
	}
}

func TestRecipientRole(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"sender", "courier", "dispatcher", "admin"} {
		role, err := ParseRecipientRole(value)
		if err != nil {
			t.Fatalf("неожиданная ошибка для %q: %v", value, err)
		}
		if role.String() != value || !role.Valid() {
			t.Errorf("роль %q разобрана неверно", value)
		}
	}

	for _, value := range []string{"", "Sender", "operator"} {
		if _, err := ParseRecipientRole(value); !errors.Is(err, ErrInvalidValue) {
			t.Errorf("значение %q должно отклоняться: %v", value, err)
		}
	}
}

func TestInboxStatus(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"accepted", "processed", "skipped", "invalid"} {
		status, err := ParseInboxStatus(value)
		if err != nil {
			t.Fatalf("неожиданная ошибка для %q: %v", value, err)
		}
		if status.String() != value || !status.Valid() {
			t.Errorf("состояние %q разобрано неверно", value)
		}
	}

	for _, value := range []string{"", "Processed", "failed"} {
		if _, err := ParseInboxStatus(value); !errors.Is(err, ErrInvalidValue) {
			t.Errorf("значение %q должно отклоняться: %v", value, err)
		}
	}
}

// TestDlqStateRequestReplay проверяет допустимость ручного повтора.
func TestDlqStateRequestReplay(t *testing.T) {
	t.Parallel()

	cases := map[DlqState]bool{
		DlqStateOpen:     true,
		DlqStateReplayed: true,
		DlqStateResolved: false,
	}

	for state, want := range cases {
		if got := state.CanRequestReplay(); got != want {
			t.Errorf("CanRequestReplay(%q) = %v, ожидалось %v", state, got, want)
		}
	}
}

func TestDlqState(t *testing.T) {
	t.Parallel()

	cases := []struct {
		value      string
		terminal   bool
		replayable bool
		unresolved bool
	}{
		{"open", false, true, true},
		{"replayed", false, false, true},
		{"resolved", true, false, false},
	}

	for _, testCase := range cases {
		t.Run(testCase.value, func(t *testing.T) {
			t.Parallel()

			state, err := ParseDlqState(testCase.value)
			if err != nil {
				t.Fatalf("неожиданная ошибка: %v", err)
			}
			if state.String() != testCase.value {
				t.Errorf("состояние разобрано неверно: %q", state)
			}
			if state.IsTerminal() != testCase.terminal || state.CanReplay() != testCase.replayable || state.IsUnresolved() != testCase.unresolved {
				t.Errorf("признаки состояния %q посчитаны неверно", state)
			}
		})
	}

	for _, value := range []string{"", "Open", "closed"} {
		if _, err := ParseDlqState(value); !errors.Is(err, ErrInvalidValue) {
			t.Errorf("значение %q должно отклоняться: %v", value, err)
		}
	}
}

func TestBindingStatus(t *testing.T) {
	t.Parallel()

	active, err := ParseBindingStatus("active")
	if err != nil || !active.IsActive() || active.String() != "active" {
		t.Fatalf("активная привязка разобрана неверно: %v", err)
	}
	revoked, err := ParseBindingStatus("revoked")
	if err != nil || revoked.IsActive() || revoked.String() != "revoked" {
		t.Fatalf("отозванная привязка разобрана неверно: %v", err)
	}
	for _, value := range []string{"", "Active", "pending"} {
		if _, err := ParseBindingStatus(value); !errors.Is(err, ErrInvalidValue) {
			t.Errorf("значение %q должно отклоняться: %v", value, err)
		}
	}
}

func TestAttemptClass(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"business", "infrastructure", "program", "contract"} {
		class, err := ParseAttemptClass(value)
		if err != nil {
			t.Fatalf("неожиданная ошибка для %q: %v", value, err)
		}
		if class.String() != value || !class.Valid() {
			t.Errorf("класс %q разобран неверно", value)
		}
	}
	for _, value := range []string{"", "Business", "network"} {
		if _, err := ParseAttemptClass(value); !errors.Is(err, ErrInvalidValue) {
			t.Errorf("значение %q должно отклоняться: %v", value, err)
		}
	}
}
