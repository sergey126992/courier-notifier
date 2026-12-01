package domain

import (
	"fmt"
	"slices"
)

// NotificationStatus — состояние записи журнала уведомлений.
//
// «Отправлено» и «отказано» терминальны для автоматических переходов.
type NotificationStatus string

// Допустимые состояния уведомления.
const (
	NotificationStatusCreated NotificationStatus = "created"
	NotificationStatusQueued  NotificationStatus = "queued"
	NotificationStatusSent    NotificationStatus = "sent"
	NotificationStatusError   NotificationStatus = "error"
	NotificationStatusFailed  NotificationStatus = "failed"
)

var notificationStatuses = []NotificationStatus{
	NotificationStatusCreated,
	NotificationStatusQueued,
	NotificationStatusSent,
	NotificationStatusError,
	NotificationStatusFailed,
}

// ParseNotificationStatus разбирает состояние уведомления из строки.
func ParseNotificationStatus(value string) (NotificationStatus, error) {
	status := NotificationStatus(value)
	if !status.Valid() {
		return "", fmt.Errorf("%w: состояние уведомления %q", ErrInvalidValue, value)
	}
	return status, nil
}

// Valid сообщает, что значение входит в закрытый перечень.
func (s NotificationStatus) Valid() bool {
	return slices.Contains(notificationStatuses, s)
}

// String возвращает строковое представление состояния.
func (s NotificationStatus) String() string { return string(s) }

// IsTerminal сообщает, что из состояния нет автоматических переходов.
func (s NotificationStatus) IsTerminal() bool {
	return s == NotificationStatusSent || s == NotificationStatusFailed
}

// Channel — канал доставки уведомления.
type Channel string

// Допустимые каналы доставки.
const (
	ChannelEmail    Channel = "email"
	ChannelPush     Channel = "push"
	ChannelTelegram Channel = "telegram"
)

var channels = []Channel{ChannelEmail, ChannelPush, ChannelTelegram}

// ParseChannel разбирает канал доставки из строки.
func ParseChannel(value string) (Channel, error) {
	channel := Channel(value)
	if !channel.Valid() {
		return "", fmt.Errorf("%w: канал доставки %q", ErrInvalidValue, value)
	}
	return channel, nil
}

// Valid сообщает, что канал входит в закрытый перечень.
func (c Channel) Valid() bool { return slices.Contains(channels, c) }

// String возвращает строковое представление канала.
func (c Channel) String() string { return string(c) }

// RecipientRole — роль получателя уведомления.
type RecipientRole string

// Допустимые роли получателя.
const (
	RecipientRoleSender     RecipientRole = "sender"
	RecipientRoleCourier    RecipientRole = "courier"
	RecipientRoleDispatcher RecipientRole = "dispatcher"
	RecipientRoleAdmin      RecipientRole = "admin"
)

var recipientRoles = []RecipientRole{
	RecipientRoleSender,
	RecipientRoleCourier,
	RecipientRoleDispatcher,
	RecipientRoleAdmin,
}

// ParseRecipientRole разбирает роль получателя из строки.
func ParseRecipientRole(value string) (RecipientRole, error) {
	role := RecipientRole(value)
	if !role.Valid() {
		return "", fmt.Errorf("%w: роль получателя %q", ErrInvalidValue, value)
	}
	return role, nil
}

// Valid сообщает, что роль входит в закрытый перечень.
func (r RecipientRole) Valid() bool { return slices.Contains(recipientRoles, r) }

// String возвращает строковое представление роли.
func (r RecipientRole) String() string { return string(r) }

// InboxStatus — терминальное состояние обработки входящего сообщения.
type InboxStatus string

// Допустимые состояния входящего сообщения.
const (
	InboxStatusAccepted  InboxStatus = "accepted"
	InboxStatusProcessed InboxStatus = "processed"
	InboxStatusSkipped   InboxStatus = "skipped"
	InboxStatusInvalid   InboxStatus = "invalid"
)

var inboxStatuses = []InboxStatus{
	InboxStatusAccepted,
	InboxStatusProcessed,
	InboxStatusSkipped,
	InboxStatusInvalid,
}

// ParseInboxStatus разбирает состояние входящего сообщения из строки.
func ParseInboxStatus(value string) (InboxStatus, error) {
	status := InboxStatus(value)
	if !status.Valid() {
		return "", fmt.Errorf("%w: состояние входящего сообщения %q", ErrInvalidValue, value)
	}
	return status, nil
}

// Valid сообщает, что значение входит в закрытый перечень.
func (s InboxStatus) Valid() bool { return slices.Contains(inboxStatuses, s) }

// String возвращает строковое представление состояния.
func (s InboxStatus) String() string { return string(s) }

// DlqState — состояние записи очереди необработанных сообщений.
type DlqState string

// Допустимые состояния записи очереди разбора.
const (
	DlqStateOpen     DlqState = "open"
	DlqStateReplayed DlqState = "replayed"
	DlqStateResolved DlqState = "resolved"
)

var dlqStates = []DlqState{DlqStateOpen, DlqStateReplayed, DlqStateResolved}

// ParseDlqState разбирает состояние записи очереди разбора из строки.
func ParseDlqState(value string) (DlqState, error) {
	state := DlqState(value)
	if !state.Valid() {
		return "", fmt.Errorf("%w: состояние записи DLQ %q", ErrInvalidValue, value)
	}
	return state, nil
}

// Valid сообщает, что значение входит в закрытый перечень.
func (s DlqState) Valid() bool { return slices.Contains(dlqStates, s) }

// String возвращает строковое представление состояния.
func (s DlqState) String() string { return string(s) }

// IsTerminal сообщает, что запись разобрана и переходов из неё нет.
func (s DlqState) IsTerminal() bool { return s == DlqStateResolved }

// CanReplay сообщает, что повтор допустим только для открытой записи.
func (s DlqState) CanReplay() bool { return s == DlqStateOpen }

// CanRequestReplay сообщает, что ручной повтор допустим: открытая запись
// и запись, уже поставленная в повтор. Разобранная запись не повторяется.
func (s DlqState) CanRequestReplay() bool {
	return s == DlqStateOpen || s == DlqStateReplayed
}

// IsUnresolved сообщает, что запись ещё участвует в глубине DLQ.
func (s DlqState) IsUnresolved() bool { return s != DlqStateResolved }

// BindingStatus — состояние привязки канала.
type BindingStatus string

// Допустимые состояния привязки канала.
const (
	BindingStatusActive  BindingStatus = "active"
	BindingStatusRevoked BindingStatus = "revoked"
)

var bindingStatuses = []BindingStatus{BindingStatusActive, BindingStatusRevoked}

// ParseBindingStatus разбирает состояние привязки канала из строки.
func ParseBindingStatus(value string) (BindingStatus, error) {
	status := BindingStatus(value)
	if !status.Valid() {
		return "", fmt.Errorf("%w: состояние привязки канала %q", ErrInvalidValue, value)
	}
	return status, nil
}

// Valid сообщает, что значение входит в закрытый перечень.
func (s BindingStatus) Valid() bool { return slices.Contains(bindingStatuses, s) }

// String возвращает строковое представление состояния.
func (s BindingStatus) String() string { return string(s) }

// IsActive сообщает, что привязка действует.
func (s BindingStatus) IsActive() bool { return s == BindingStatusActive }

// AttemptClass — класс причины неудачной попытки отправки.
type AttemptClass string

// Допустимые классы причин.
const (
	AttemptClassBusiness       AttemptClass = "business"
	AttemptClassInfrastructure AttemptClass = "infrastructure"
	AttemptClassProgram        AttemptClass = "program"
	AttemptClassContract       AttemptClass = "contract"
)

var attemptClasses = []AttemptClass{
	AttemptClassBusiness,
	AttemptClassInfrastructure,
	AttemptClassProgram,
	AttemptClassContract,
}

// ParseAttemptClass разбирает класс причины из строки.
func ParseAttemptClass(value string) (AttemptClass, error) {
	class := AttemptClass(value)
	if !class.Valid() {
		return "", fmt.Errorf("%w: класс попытки %q", ErrInvalidValue, value)
	}
	return class, nil
}

// Valid сообщает, что класс входит в закрытый перечень.
func (c AttemptClass) Valid() bool { return slices.Contains(attemptClasses, c) }

// String возвращает строковое представление класса.
func (c AttemptClass) String() string { return string(c) }
