package compat_test

import (
	"slices"
	"testing"

	"github.com/sergey126992/courier-notifier/internal/domain"
)

// legacyStatuses — состояния журнала прежнего сервиса из NotificationStatus.php.
var legacyStatuses = []string{"created", "queued", "sent", "error", "failed"}

// legacyDlqStates — состояния записи очереди отказов из DlqState.php.
var legacyDlqStates = []string{"open", "replayed", "resolved"}

// legacyOnlyCodes — коды прежнего сервиса, которых нет в домене нового.
//
// Эти коды описывают состояние брокера и метрик: в журнале уведомлений они не
// хранятся ни в прежнем, ни в новом сервисе. В новом сервисе состояние
// брокера видно в /health, а состояние метрик — в журнале техническим кодом,
// поэтому поведение получателей не меняется.
var legacyOnlyCodes = []string{
	"EVENT_TRANSPORT_UNAVAILABLE",
	"EVENT_CONSUMER_FAILED",
	"EVENT_ACK_FAILED",
	"BROKER_UNAVAILABLE",
	"METRICS_UNAVAILABLE",
}

// TestStatusesMatchLegacyService сверяет состояния журнала с прежним сервисом.
func TestStatusesMatchLegacyService(t *testing.T) {
	t.Parallel()

	legacy := legacyConstants(t, "NotificationStatus.php")
	if !equalSets(legacy, domainValues(legacyStatuses)) {
		t.Fatalf("состояния прежнего сервиса = %v", legacy)
	}

	for _, value := range legacy {
		status, err := domain.ParseNotificationStatus(value)
		if err != nil {
			t.Errorf("состояние %q не известно домену: %v", value, err)
			continue
		}

		// Терминальные состояния совпадают: из «отправлено» и «не отправлено»
		// автоматических переходов нет ни в одном сервисе.
		wantTerminal := value == "sent" || value == "failed"
		if status.IsTerminal() != wantTerminal {
			t.Errorf("состояние %q: терминальность = %v, ожидалась %v",
				value, status.IsTerminal(), wantTerminal)
		}
	}

	if _, err := domain.ParseNotificationStatus("delivered"); err == nil {
		t.Error("домен принял состояние, которого нет в прежнем сервисе")
	}
}

// TestDlqStatesMatchLegacyService сверяет состояния очереди отказов.
func TestDlqStatesMatchLegacyService(t *testing.T) {
	t.Parallel()

	legacy := legacyConstants(t, "DlqState.php")
	if !equalSets(legacy, domainValues(legacyDlqStates)) {
		t.Fatalf("состояния очереди отказов прежнего сервиса = %v", legacy)
	}

	for _, value := range legacy {
		state, err := domain.ParseDlqState(value)
		if err != nil {
			t.Errorf("состояние очереди %q не известно домену: %v", value, err)
			continue
		}

		// Терминально только «разобрано»; повтор допустим у открытой записи.
		if state.IsTerminal() != (value == "resolved") {
			t.Errorf("состояние %q: терминальность = %v", value, state.IsTerminal())
		}
		if state.CanReplay() != (value == "open") {
			t.Errorf("состояние %q: повтор = %v", value, state.CanReplay())
		}
		if state.IsUnresolved() != (value != "resolved") {
			t.Errorf("состояние %q: участие в глубине = %v", value, state.IsUnresolved())
		}
	}
}

// TestErrorCodesMatchLegacyService сверяет коды причин отказа.
//
// Каждый код прежнего сервиса, кроме перечисленных в legacyOnlyCodes, должен
// быть известен домену: иначе монолит получит в отчёте незнакомую причину.
func TestErrorCodesMatchLegacyService(t *testing.T) {
	t.Parallel()

	legacy := legacyConstants(t, "NotificationErrorCode.php")
	if len(legacy) < 30 {
		t.Fatalf("кодов прежнего сервиса неожиданно мало: %d", len(legacy))
	}

	known := 0
	for _, code := range legacy {
		if slices.Contains(legacyOnlyCodes, code) {
			continue
		}

		if !domain.ErrorCode(code).Valid() {
			t.Errorf("код %q прежнего сервиса не известен домену", code)
			continue
		}
		known++
	}

	if known < len(legacy)-len(legacyOnlyCodes) {
		t.Fatalf("известных кодов %d, ожидалось %d", known, len(legacy)-len(legacyOnlyCodes))
	}

	// Перечисленные отличия должны оставаться осознанными: их появление в
	// домене означает, что таблица отличий устарела.
	for _, code := range legacyOnlyCodes {
		if !slices.Contains(legacy, code) {
			t.Errorf("код %q исчез из прежнего сервиса: обновите таблицу отличий", code)
		}
		if domain.ErrorCode(code).Valid() {
			t.Errorf("код %q появился в домене: уберите его из таблицы отличий", code)
		}
	}
}

// TestAttemptClassesMatchLegacyMeanings сверяет классы причин.
func TestAttemptClassesMatchLegacyMeanings(t *testing.T) {
	t.Parallel()

	// Классы прежнего сервиса: бизнес, инфраструктура, программа, контракт.
	classes := []domain.AttemptClass{
		domain.AttemptClassBusiness,
		domain.AttemptClassInfrastructure,
		domain.AttemptClassProgram,
		domain.AttemptClassContract,
	}

	for _, class := range classes {
		if !class.Valid() {
			t.Errorf("класс %q не известен домену", class)
		}
	}

	// Классы причин совпадают по смыслу: бизнес и контракт не повторяются,
	// инфраструктура повторяется по расписанию.
	if class, _, decision := domain.Classify(domain.ErrTemplateNotFound); class != domain.AttemptClassBusiness ||
		decision == domain.DecisionRetry {
		t.Errorf("отсутствие шаблона: класс %q, решение %q", class, decision)
	}
	if class, _, decision := domain.Classify(domain.ErrContractInvalid); class != domain.AttemptClassContract ||
		decision == domain.DecisionRetry {
		t.Errorf("невалидный конверт: класс %q, решение %q", class, decision)
	}
	if class, _, decision := domain.Classify(domain.ErrSendFailed); class != domain.AttemptClassInfrastructure ||
		decision != domain.DecisionRetry {
		t.Errorf("сбой отправки: класс %q, решение %q", class, decision)
	}
}
