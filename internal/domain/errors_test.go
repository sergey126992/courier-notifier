package domain

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestClassify(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		err      error
		class    AttemptClass
		code     ErrorCode
		decision Decision
	}{
		{"получатель", ErrRecipientUnknown, AttemptClassBusiness, ErrorCodeRecipientUnknown, DecisionFail},
		{"шаблон", ErrTemplateNotFound, AttemptClassBusiness, ErrorCodeTemplateNotFound, DecisionFail},
		{"уже отправлено", ErrAlreadySent, AttemptClassBusiness, ErrorCodeAlreadySent, DecisionSkip},
		{"канал", ErrChannelUnavailable, AttemptClassBusiness, ErrorCodeChannelUnavailable, DecisionFallback},
		{"провайдер", ErrProviderRejected, AttemptClassBusiness, ErrorCodeProviderRejected, DecisionFallback},
		{"отправка", ErrSendFailed, AttemptClassInfrastructure, ErrorCodeSendFailed, DecisionRetry},
		{"программа", ErrProgram, AttemptClassProgram, ErrorCodeProgram, DecisionFail},
		{"контракт невалиден", ErrContractInvalid, AttemptClassContract, ErrorCodeContractInvalid, DecisionInvalid},
		{"контракт неизвестен", ErrContractUnknown, AttemptClassContract, ErrorCodeContractUnknown, DecisionInvalid},
		{"DLQ не найден", ErrDlqNotFound, AttemptClassBusiness, ErrorCodeDlqNotFound, DecisionFail},
		{"DLQ разобран", ErrDlqAlreadyResolved, AttemptClassBusiness, ErrorCodeDlqAlreadyResolved, DecisionSkip},
		{"канал предпочтения", ErrPreferenceInvalidChannel, AttemptClassBusiness, ErrorCodePreferenceInvalidChannel, DecisionFail},
		{"локаль предпочтения", ErrPreferenceInvalidLocale, AttemptClassBusiness, ErrorCodePreferenceInvalidLocale, DecisionFail},
		{"окно предпочтения", ErrPreferenceInvalidQuietHours, AttemptClassBusiness, ErrorCodePreferenceInvalidQuietHours, DecisionFail},
		{"критичное без email", ErrPreferenceCriticalChannel, AttemptClassBusiness, ErrorCodePreferenceCriticalChannel, DecisionFail},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			class, code, decision := Classify(testCase.err)
			if class != testCase.class || code != testCase.code || decision != testCase.decision {
				t.Errorf("Classify = %q/%q/%q", class, code, decision)
			}
		})
	}

	class, code, decision := Classify(nil)
	if class != "" || code != "" || decision != DecisionNone {
		t.Errorf("Classify(nil) = %q/%q/%q", class, code, decision)
	}

	class, code, decision = Classify(errors.New("совсем неизвестная ошибка"))
	if class != AttemptClassProgram || code != ErrorCodeProgram || decision != DecisionFail {
		t.Errorf("неизвестная ошибка классифицирована как %q/%q/%q", class, code, decision)
	}
}

func TestClassifyWrapped(t *testing.T) {
	t.Parallel()

	wrapped := fmt.Errorf("отправка письма: %w", ErrSendFailed)
	class, code, decision := Classify(wrapped)
	if class != AttemptClassInfrastructure || code != ErrorCodeSendFailed || decision != DecisionRetry {
		t.Errorf("обёрнутая ошибка классифицирована неверно: %q/%q/%q", class, code, decision)
	}

	wrapOverWrap := fmt.Errorf("верхний уровень: %w", wrapped)
	if !errors.Is(wrapOverWrap, ErrSendFailed) {
		t.Error("errors.Is не находит вложенную ошибку")
	}

	cause := errors.New("connection reset")
	withCause := WrapError(ErrSendFailed, cause)
	if !errors.Is(withCause, ErrSendFailed) || !errors.Is(withCause, cause) {
		t.Error("WrapError не сохраняет обе причины")
	}
	wrappedClass, wrappedCode, wrappedDecision := Classify(withCause)
	baseClass, baseCode, baseDecision := Classify(ErrSendFailed)
	if wrappedClass != baseClass || wrappedCode != baseCode || wrappedDecision != baseDecision {
		t.Error("классификация обёрнутой причины изменилась")
	}

	if wrapped := WrapError(ErrSendFailed, nil); !errors.Is(wrapped, ErrSendFailed) {
		t.Error("WrapError без причины должен возвращать sentinel")
	}
}

func TestErrorIdentity(t *testing.T) {
	t.Parallel()

	duplicate := &Error{Code: ErrorCodeSendFailed, Class: AttemptClassInfrastructure}
	if !errors.Is(duplicate, ErrSendFailed) {
		t.Error("ошибки с одним кодом должны совпадать через errors.Is")
	}
	if errors.Is(duplicate, ErrProgram) {
		t.Error("ошибки с разными кодами не должны совпадать")
	}
	if !errors.Is(fmt.Errorf("обёртка: %w", duplicate), ErrSendFailed) {
		t.Error("обёрнутая ошибка с тем же кодом должна находиться")
	}

	var domainErr *Error
	if !errors.As(fmt.Errorf("обёртка: %w", ErrProviderRejected), &domainErr) {
		t.Fatal("errors.As не находит типизированную ошибку")
	}
	if domainErr.Code != ErrorCodeProviderRejected {
		t.Errorf("код = %q", domainErr.Code)
	}

	if (&Error{Code: ErrorCodeProgram}).Error() != string(ErrorCodeProgram) {
		t.Error("ошибка без текста должна печатать код")
	}
	if (&Error{Code: ErrorCodeProgram, Message: "сбой"}).Error() != "сбой (NOTIFICATION_PROGRAM_ERROR)" {
		t.Error("ошибка печатает текст неверно")
	}
}

func TestErrorCodes(t *testing.T) {
	t.Parallel()

	for _, code := range errorCodes {
		if !code.Valid() || code.String() != string(code) {
			t.Errorf("код %q невалиден", code)
		}
	}
	if ErrorCode("UNKNOWN").Valid() || ErrorCode("").Valid() {
		t.Error("неизвестный код признан допустимым")
	}
}

func TestSanitizeMessage(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		input    string
		expected string
		forbid   []string
	}{
		{
			name:     "почта",
			input:    "SMTP error for user@example.com",
			expected: "SMTP error for [email]",
		},
		{
			name:     "телефон",
			input:    "не дозвонились на +7 (999) 123-45-67",
			expected: "не дозвонились на [телефон]",
		},
		{
			name:     "bearer токен",
			input:    "Authorization: Bearer abcdef1234567890",
			expected: "Authorization: [токен]",
		},
		{
			name:     "токен в параметре",
			input:    "request failed token=supersecretvalue",
			expected: "request failed [токен]",
		},
		{
			name:     "короткое число",
			input:    "код ошибки 42",
			expected: "код ошибки 42",
		},
		{
			name:     "пробелы и переводы строк",
			input:    "  a\n\t b  ",
			expected: "a b",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got := SanitizeMessage(testCase.input)
			if got != testCase.expected {
				t.Errorf("SanitizeMessage = %q, ожидалось %q", got, testCase.expected)
			}
			for _, fragment := range testCase.forbid {
				if strings.Contains(got, fragment) {
					t.Errorf("в тексте осталось %q: %q", fragment, got)
				}
			}
		})
	}

	if got := SanitizeMessage("   "); got != "" {
		t.Errorf("пустой текст = %q", got)
	}

	long := strings.Repeat("я", 300)
	if got := SanitizeMessage(long); len([]rune(got)) != DefaultAttemptMessageLimit {
		t.Errorf("длина усечённого текста = %d", len([]rune(got)))
	}

	if got := SanitizeMessageWithLimit(strings.Repeat("a", 100), 10); len(got) != 32 {
		t.Errorf("минимальная длина = %d, ожидалось 32", len(got))
	}
}

func TestSanitizeRemovesPersonalData(t *testing.T) {
	t.Parallel()

	message := "письмо на ivan.petrov@example.com, телефон +7 999 123 45 67, token=abcdef123456789"
	sanitized := SanitizeMessage(message)

	for _, fragment := range []string{"ivan.petrov@example.com", "+7 999 123 45 67", "abcdef123456789"} {
		if strings.Contains(sanitized, fragment) {
			t.Errorf("персональные данные остались в тексте: %q", sanitized)
		}
	}
	if !strings.Contains(sanitized, "[email]") || !strings.Contains(sanitized, "[телефон]") || !strings.Contains(sanitized, "[токен]") {
		t.Errorf("метки очистки отсутствуют: %q", sanitized)
	}
}
