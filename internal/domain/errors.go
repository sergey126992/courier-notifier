package domain

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// ErrorCode — внутренний код причины, совпадающий с кодом Laravel-сервиса.
type ErrorCode string

// Коды причин домена.
const (
	ErrorCodeRecipientUnknown   ErrorCode = "NOTIFICATION_RECIPIENT_UNKNOWN"
	ErrorCodeTemplateNotFound   ErrorCode = "NOTIFICATION_TEMPLATE_NOT_FOUND"
	ErrorCodeAlreadySent        ErrorCode = "NOTIFICATION_ALREADY_SENT"
	ErrorCodeChannelUnavailable ErrorCode = "NOTIFICATION_CHANNEL_UNAVAILABLE"
	ErrorCodeProviderRejected   ErrorCode = "NOTIFICATION_PROVIDER_REJECTED"
	ErrorCodeSendFailed         ErrorCode = "NOTIFICATION_SEND_FAILED"
	ErrorCodeProgram            ErrorCode = "NOTIFICATION_PROGRAM_ERROR"
	ErrorCodeContractInvalid    ErrorCode = "EVENT_CONTRACT_INVALID"
	ErrorCodeContractUnknown    ErrorCode = "EVENT_CONTRACT_UNKNOWN"
	ErrorCodeDlqNotFound        ErrorCode = "DLQ_ENTRY_NOT_FOUND"
	ErrorCodeDlqAlreadyResolved ErrorCode = "DLQ_ENTRY_ALREADY_RESOLVED"

	ErrorCodePreferenceInvalidChannel      ErrorCode = "PREFERENCE_INVALID_CHANNEL"
	ErrorCodePreferenceInvalidEventType    ErrorCode = "PREFERENCE_INVALID_EVENT_TYPE"
	ErrorCodePreferenceEventTypeNotAllowed ErrorCode = "PREFERENCE_EVENT_TYPE_NOT_ALLOWED"
	ErrorCodePreferenceInvalidLocale       ErrorCode = "PREFERENCE_INVALID_LOCALE"
	ErrorCodePreferenceInvalidQuietHours   ErrorCode = "PREFERENCE_INVALID_QUIET_HOURS"
	ErrorCodePreferenceCriticalChannel     ErrorCode = "PREFERENCE_CRITICAL_CHANNEL_REQUIRED"

	ErrorCodeTelegramLinkInvalid     ErrorCode = "TELEGRAM_LINK_TOKEN_INVALID"
	ErrorCodeTelegramLinkExpired     ErrorCode = "TELEGRAM_LINK_TOKEN_EXPIRED"
	ErrorCodeTelegramBindingAbsent   ErrorCode = "TELEGRAM_BINDING_ABSENT"
	ErrorCodeTelegramChannelDisabled ErrorCode = "TELEGRAM_CHANNEL_DISABLED"
	ErrorCodeTelegramWebhookSecret   ErrorCode = "TELEGRAM_WEBHOOK_SECRET_INVALID"
	ErrorCodeTelegramChatNotFound    ErrorCode = "TELEGRAM_CHAT_NOT_FOUND"
	ErrorCodeTelegramRateLimited     ErrorCode = "TELEGRAM_RATE_LIMITED"
	ErrorCodeTelegramAPIFailed       ErrorCode = "TELEGRAM_API_FAILED"
	ErrorCodeTelegramRequestRejected ErrorCode = "TELEGRAM_REQUEST_REJECTED"

	ErrorCodeDeviceUnregistered      ErrorCode = "NOTIFICATION_DEVICE_UNREGISTERED"
	ErrorCodePushTokenMissing        ErrorCode = "NOTIFICATION_PUSH_TOKEN_MISSING"
	ErrorCodePushProviderUnavailable ErrorCode = "PUSH_PROVIDER_UNAVAILABLE"
	ErrorCodePushProviderRateLimited ErrorCode = "PUSH_PROVIDER_RATE_LIMITED"
	ErrorCodePushProviderRejected    ErrorCode = "PUSH_PROVIDER_REJECTED"
	ErrorCodeDeviceTokenInvalid      ErrorCode = "DEVICE_TOKEN_INVALID"
	ErrorCodeDeviceTokenUnknown      ErrorCode = "DEVICE_TOKEN_UNKNOWN" //nolint:gosec // код ошибки, а не секрет
)

var errorCodes = []ErrorCode{
	ErrorCodeRecipientUnknown,
	ErrorCodeTemplateNotFound,
	ErrorCodeAlreadySent,
	ErrorCodeChannelUnavailable,
	ErrorCodeProviderRejected,
	ErrorCodeSendFailed,
	ErrorCodeProgram,
	ErrorCodeContractInvalid,
	ErrorCodeContractUnknown,
	ErrorCodeDlqNotFound,
	ErrorCodeDlqAlreadyResolved,
	ErrorCodePreferenceInvalidChannel,
	ErrorCodePreferenceInvalidEventType,
	ErrorCodePreferenceEventTypeNotAllowed,
	ErrorCodePreferenceInvalidLocale,
	ErrorCodePreferenceInvalidQuietHours,
	ErrorCodePreferenceCriticalChannel,
	ErrorCodeTelegramLinkInvalid,
	ErrorCodeTelegramLinkExpired,
	ErrorCodeTelegramBindingAbsent,
	ErrorCodeTelegramChannelDisabled,
	ErrorCodeTelegramWebhookSecret,
	ErrorCodeTelegramChatNotFound,
	ErrorCodeTelegramRateLimited,
	ErrorCodeTelegramAPIFailed,
	ErrorCodeTelegramRequestRejected,
	ErrorCodeDeviceUnregistered,
	ErrorCodePushTokenMissing,
	ErrorCodePushProviderUnavailable,
	ErrorCodePushProviderRateLimited,
	ErrorCodePushProviderRejected,
	ErrorCodeDeviceTokenInvalid,
	ErrorCodeDeviceTokenUnknown,
}

// Valid сообщает, что код входит в закрытый перечень.
func (c ErrorCode) Valid() bool { return slices.Contains(errorCodes, c) }

// String возвращает строковое представление кода.
func (c ErrorCode) String() string { return string(c) }

// Decision — решение по причине отказа.
type Decision string

// Допустимые решения по причине отказа.
const (
	DecisionNone     Decision = ""
	DecisionRetry    Decision = "retry"
	DecisionFail     Decision = "fail"
	DecisionSkip     Decision = "skip"
	DecisionFallback Decision = "fallback"
	DecisionInvalid  Decision = "invalid"
)

// Error — типизированная ошибка домена с кодом и классом причины.
type Error struct {
	Code    ErrorCode
	Class   AttemptClass
	Message string
	Cause   error
}

// Error возвращает текст причины с кодом.
func (e *Error) Error() string {
	if e.Message == "" {
		return string(e.Code)
	}
	return e.Message + " (" + string(e.Code) + ")"
}

// Unwrap возвращает вложенную причину.
func (e *Error) Unwrap() error { return e.Cause }

// Is сравнивает ошибки по коду, а не по тексту.
func (e *Error) Is(target error) bool {
	var other *Error
	if !errors.As(target, &other) {
		return false
	}
	return other != nil && other.Code == e.Code
}

func newDomainError(code ErrorCode, class AttemptClass, message string) *Error {
	return &Error{Code: code, Class: class, Message: message}
}

// Сентинельные ошибки домена.
var (
	ErrRecipientUnknown              = newDomainError(ErrorCodeRecipientUnknown, AttemptClassBusiness, "получатель уведомления не определён")
	ErrTemplateNotFound              = newDomainError(ErrorCodeTemplateNotFound, AttemptClassBusiness, "шаблон уведомления не найден")
	ErrAlreadySent                   = newDomainError(ErrorCodeAlreadySent, AttemptClassBusiness, "уведомление уже отправлено")
	ErrChannelUnavailable            = newDomainError(ErrorCodeChannelUnavailable, AttemptClassBusiness, "канал уведомления недоступен")
	ErrProviderRejected              = newDomainError(ErrorCodeProviderRejected, AttemptClassBusiness, "провайдер отклонил сообщение")
	ErrSendFailed                    = newDomainError(ErrorCodeSendFailed, AttemptClassInfrastructure, "отправка не удалась")
	ErrProgram                       = newDomainError(ErrorCodeProgram, AttemptClassProgram, "программная ошибка обработки")
	ErrContractInvalid               = newDomainError(ErrorCodeContractInvalid, AttemptClassContract, "контракт события нарушен")
	ErrContractUnknown               = newDomainError(ErrorCodeContractUnknown, AttemptClassContract, "тип события неизвестен")
	ErrDlqNotFound                   = newDomainError(ErrorCodeDlqNotFound, AttemptClassBusiness, "запись DLQ не найдена")
	ErrDlqAlreadyResolved            = newDomainError(ErrorCodeDlqAlreadyResolved, AttemptClassBusiness, "запись DLQ уже разобрана")
	ErrPreferenceInvalidChannel      = newDomainError(ErrorCodePreferenceInvalidChannel, AttemptClassBusiness, "канал предпочтения недопустим")
	ErrPreferenceInvalidEventType    = newDomainError(ErrorCodePreferenceInvalidEventType, AttemptClassBusiness, "тип события предпочтения недопустим")
	ErrPreferenceEventTypeNotAllowed = newDomainError(ErrorCodePreferenceEventTypeNotAllowed, AttemptClassBusiness, "тип события недоступен роли")
	ErrPreferenceInvalidLocale       = newDomainError(ErrorCodePreferenceInvalidLocale, AttemptClassBusiness, "локаль предпочтения не поддерживается")
	ErrPreferenceInvalidQuietHours   = newDomainError(ErrorCodePreferenceInvalidQuietHours, AttemptClassBusiness, "окно тихих часов недопустимо")
	ErrPreferenceCriticalChannel     = newDomainError(ErrorCodePreferenceCriticalChannel, AttemptClassBusiness, "критичное событие требует email")

	ErrTelegramLinkInvalid     = newDomainError(ErrorCodeTelegramLinkInvalid, AttemptClassBusiness, "токен привязки недействителен")
	ErrTelegramLinkExpired     = newDomainError(ErrorCodeTelegramLinkExpired, AttemptClassBusiness, "срок действия токена привязки истёк")
	ErrTelegramBindingAbsent   = newDomainError(ErrorCodeTelegramBindingAbsent, AttemptClassBusiness, "активной привязки Telegram нет")
	ErrTelegramChannelDisabled = newDomainError(ErrorCodeTelegramChannelDisabled, AttemptClassBusiness, "канал Telegram выключен")
	ErrTelegramWebhookSecret   = newDomainError(ErrorCodeTelegramWebhookSecret, AttemptClassBusiness, "секрет вебхука Telegram не совпал")
	ErrTelegramChatNotFound    = newDomainError(ErrorCodeTelegramChatNotFound, AttemptClassBusiness, "чат Telegram недоступен")
	ErrTelegramRateLimited     = newDomainError(ErrorCodeTelegramRateLimited, AttemptClassInfrastructure, "Telegram ограничил частоту запросов")
	ErrTelegramAPIFailed       = newDomainError(ErrorCodeTelegramAPIFailed, AttemptClassInfrastructure, "отправка через Bot API не выполнена")
	ErrTelegramRequestRejected = newDomainError(ErrorCodeTelegramRequestRejected, AttemptClassBusiness, "Bot API отклонил запрос")

	ErrDeviceUnregistered      = newDomainError(ErrorCodeDeviceUnregistered, AttemptClassBusiness, "токен устройства отозван провайдером")
	ErrPushTokenMissing        = newDomainError(ErrorCodePushTokenMissing, AttemptClassBusiness, "действующего токена устройства нет")
	ErrPushProviderUnavailable = newDomainError(ErrorCodePushProviderUnavailable, AttemptClassInfrastructure, "провайдер push недоступен")
	ErrPushProviderRateLimited = newDomainError(ErrorCodePushProviderRateLimited, AttemptClassInfrastructure, "провайдер push ограничил частоту")
	ErrPushProviderRejected    = newDomainError(ErrorCodePushProviderRejected, AttemptClassBusiness, "провайдер push отклонил сообщение")
	ErrDeviceTokenInvalid      = newDomainError(ErrorCodeDeviceTokenInvalid, AttemptClassBusiness, "поля токена устройства недопустимы")
	ErrDeviceTokenUnknown      = newDomainError(ErrorCodeDeviceTokenUnknown, AttemptClassBusiness, "токен устройства не найден")
)

// Прочие ошибки домена.
var (
	ErrInvalidValue      = errors.New("недопустимое значение")
	ErrInvalidTransition = errors.New("недопустимый переход состояния")
)

// RetryAfterError — причина с плановым временем повтора от провайдера.
//
// Домен не знает про конкретные API: значение «не раньше» передаётся как есть
// и становится моментом следующей попытки.
type RetryAfterError struct {
	// Err — типизированная причина домена.
	Err *Error
	// At — момент, раньше которого повторять бессмысленно.
	At time.Time
}

// Error возвращает текст причины с кодом.
func (e *RetryAfterError) Error() string { return e.Err.Error() }

// Unwrap возвращает типизированную причину.
func (e *RetryAfterError) Unwrap() error { return e.Err }

// RetryAfter возвращает момент планового повтора.
func (e *RetryAfterError) RetryAfter() time.Time { return e.At }

// WithRetryAfter добавляет к причине плановое время повтора.
func WithRetryAfter(base *Error, at time.Time) error {
	return &RetryAfterError{Err: base, At: at}
}

// WrapError оборачивает причину, сохраняя sentinel через %w.
func WrapError(base *Error, cause error) error {
	if cause == nil {
		return base
	}
	return fmt.Errorf("%w: %w", base, cause)
}

// Classify возвращает класс, код и решение по ошибке без обращения к сети.
func Classify(err error) (AttemptClass, ErrorCode, Decision) {
	if err == nil {
		return "", "", DecisionNone
	}

	var domainErr *Error
	if errors.As(err, &domainErr) {
		return domainErr.Class, domainErr.Code, decisionFor(domainErr.Code)
	}

	return AttemptClassProgram, ErrorCodeProgram, DecisionFail
}

func decisionFor(code ErrorCode) Decision {
	switch code {
	case ErrorCodeAlreadySent, ErrorCodeDlqAlreadyResolved:
		return DecisionSkip
	case ErrorCodeChannelUnavailable, ErrorCodeProviderRejected,
		ErrorCodeTelegramChatNotFound, ErrorCodeTelegramRequestRejected,
		ErrorCodeDeviceUnregistered, ErrorCodePushTokenMissing, ErrorCodePushProviderRejected:
		return DecisionFallback
	case ErrorCodeContractInvalid, ErrorCodeContractUnknown:
		return DecisionInvalid
	case ErrorCodeSendFailed, ErrorCodeTelegramRateLimited, ErrorCodeTelegramAPIFailed,
		ErrorCodePushProviderUnavailable, ErrorCodePushProviderRateLimited:
		return DecisionRetry
	default:
		return DecisionFail
	}
}
