package http

import (
	"strconv"
	"strings"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/channels"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Коллекции ответов со страницей.
type pageResponse[T any] struct {
	Data       []T     `json:"data"`
	NextCursor *string `json:"next_cursor"`
}

// notificationDTO — строка журнала уведомлений без персональных данных.
type notificationDTO struct {
	ID            int64   `json:"id"`
	EventID       string  `json:"event_id"`
	OrderID       *int64  `json:"order_id"`
	RecipientID   int64   `json:"recipient_id"`
	RecipientRole string  `json:"recipient_role"`
	Channel       string  `json:"channel"`
	EventType     string  `json:"event_type"`
	Template      string  `json:"template"`
	Status        string  `json:"status"`
	Attempts      int     `json:"attempts"`
	ErrorCode     *string `json:"error_code"`
	CreatedAt     string  `json:"created_at"`
	UpdatedAt     string  `json:"updated_at"`
	SentAt        *string `json:"sent_at"`
}

// newNotificationDTO собирает строку журнала для ответа.
func newNotificationDTO(notification domain.Notification) notificationDTO {
	dto := notificationDTO{
		ID:            notification.ID.Int64(),
		EventID:       string(notification.EventID),
		RecipientID:   notification.RecipientID.Int64(),
		RecipientRole: notification.Role.String(),
		Channel:       notification.Channel.String(),
		EventType:     notification.EventType.String(),
		Template:      notification.Template.String(),
		Status:        notification.Status.String(),
		Attempts:      notification.Attempts,
		CreatedAt:     notification.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:     notification.UpdatedAt.UTC().Format(time.RFC3339),
	}

	if notification.OrderID != "" {
		if value, err := parseInt64(string(notification.OrderID)); err == nil {
			dto.OrderID = &value
		}
	}
	if notification.LastErrorCode != "" {
		code := notification.LastErrorCode.String()
		dto.ErrorCode = &code
	}
	if notification.SentAt != nil {
		moment := notification.SentAt.UTC().Format(time.RFC3339)
		dto.SentAt = &moment
	}

	return dto
}

// pushMessageDTO — сообщение журнала push без адресов и токенов.
type pushMessageDTO struct {
	ID             int64   `json:"id"`
	NotificationID *int64  `json:"notification_id"`
	Template       string  `json:"template"`
	Body           string  `json:"body"`
	SentAt         *string `json:"sent_at"`
}

// newPushMessageDTO собирает сообщение журнала push для ответа.
func newPushMessageDTO(message ports.PushRecord) pushMessageDTO {
	dto := pushMessageDTO{
		ID:       message.ID,
		Template: message.Template.String(),
		Body:     message.Body,
	}
	if message.NotificationID != nil {
		value := message.NotificationID.Int64()
		dto.NotificationID = &value
	}
	if message.SentAt != nil {
		moment := message.SentAt.UTC().Format(time.RFC3339)
		dto.SentAt = &moment
	}

	return dto
}

// dlqEntryDTO — снимок записи очереди отказов без тела сообщения.
type dlqEntryDTO struct {
	ID             int64   `json:"id"`
	NotificationID int64   `json:"notification_id"`
	EventID        string  `json:"event_id"`
	EventType      string  `json:"event_type"`
	OrderID        *int64  `json:"order_id"`
	Channel        string  `json:"channel"`
	State          string  `json:"state"`
	ErrorClass     *string `json:"error_class"`
	ErrorCode      *string `json:"error_code"`
	Attempts       int     `json:"attempts"`
	ReplayCount    int     `json:"replay_count"`
	FailedAt       string  `json:"failed_at"`
}

// newDlqEntryDTO собирает снимок записи очереди для ответа.
func newDlqEntryDTO(entry ports.DlqRecord) dlqEntryDTO {
	dto := dlqEntryDTO{
		ID:             entry.ID,
		NotificationID: entry.NotificationID.Int64(),
		EventID:        string(entry.EventID),
		EventType:      entry.EventType.String(),
		OrderID:        entry.OrderID,
		Channel:        entry.Channel.String(),
		State:          entry.State.String(),
		ErrorClass:     entry.ErrorClass,
		ErrorCode:      entry.ErrorCode,
		Attempts:       entry.Attempts,
		ReplayCount:    entry.ReplayCount,
		FailedAt:       entry.FailedAt.UTC().Format(time.RFC3339),
	}

	return dto
}

// dlqReplayDTO — итог повтора записи очереди отказов.
type dlqReplayDTO struct {
	ID             int64   `json:"id"`
	NotificationID int64   `json:"notification_id"`
	State          string  `json:"state"`
	ReplayCount    int     `json:"replay_count"`
	LastReplayedAt *string `json:"last_replayed_at"`
}

// newDlqReplayDTO собирает итог повтора записи очереди.
func newDlqReplayDTO(entry ports.DlqRecord) dlqReplayDTO {
	dto := dlqReplayDTO{
		ID:             entry.ID,
		NotificationID: entry.NotificationID.Int64(),
		State:          entry.State.String(),
		ReplayCount:    entry.ReplayCount,
	}
	if entry.LastReplayedAt != nil {
		moment := entry.LastReplayedAt.UTC().Format(time.RFC3339)
		dto.LastReplayedAt = &moment
	}

	return dto
}

// quietHoursDTO — окно тихих часов в ответе настроек.
type quietHoursDTO struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Timezone string `json:"timezone"`
}

// preferenceDTO — действующая настройка получателя с пометкой источника.
type preferenceDTO struct {
	EventType  string         `json:"event_type"`
	Channels   []string       `json:"channels"`
	Source     string         `json:"source"`
	QuietHours *quietHoursDTO `json:"quiet_hours"`
	Locale     string         `json:"locale"`
}

// preferencesResponse — действующие настройки получателя.
type preferencesResponse struct {
	UserID      int64           `json:"user_id"`
	Preferences []preferenceDTO `json:"preferences"`
}

// newPreferencesResponse собирает ответ настроек.
func newPreferencesResponse(recipientID domain.RecipientID, items []domain.EffectivePreference) preferencesResponse {
	preferences := make([]preferenceDTO, 0, len(items))

	for _, item := range items {
		channels := make([]string, 0, len(item.Channels))
		for _, channel := range item.Channels {
			channels = append(channels, channel.String())
		}

		dto := preferenceDTO{
			EventType: item.EventType.String(),
			Channels:  channels,
			Source:    item.Source.String(),
			Locale:    item.Locale.String(),
		}
		if item.QuietHours != nil {
			dto.QuietHours = &quietHoursDTO{
				From:     item.QuietHours.From(),
				To:       item.QuietHours.To(),
				Timezone: item.QuietHours.Timezone(),
			}
		}

		preferences = append(preferences, dto)
	}

	return preferencesResponse{UserID: recipientID.Int64(), Preferences: preferences}
}

// deviceTokenDTO — токен устройства без самого токена.
type deviceTokenDTO struct {
	ID          int64   `json:"id"`
	UserID      int64   `json:"user_id"`
	Platform    string  `json:"platform"`
	Fingerprint string  `json:"fingerprint"`
	Locale      string  `json:"locale,omitempty"`
	AppVersion  string  `json:"app_version,omitempty"`
	LastSeenAt  string  `json:"last_seen_at"`
	RevokedAt   *string `json:"revoked_at"`
}

// deviceTokenData — обёртка ответа токена устройства.
type deviceTokenData struct {
	Data deviceTokenDTO `json:"data"`
}

// newDeviceTokenData собирает ответ токена устройства.
func newDeviceTokenData(view channels.DeviceTokenView) deviceTokenData {
	dto := deviceTokenDTO{
		ID:          view.ID,
		UserID:      view.UserID.Int64(),
		Platform:    view.Platform,
		Fingerprint: view.Fingerprint,
		AppVersion:  view.AppVersion,
		LastSeenAt:  view.LastSeenAt.UTC().Format(time.RFC3339),
	}
	if view.Locale != "" {
		dto.Locale = view.Locale.String()
	}
	if view.RevokedAt != nil {
		dto.RevokedAt = momentPointer(*view.RevokedAt)
	}

	return deviceTokenData{Data: dto}
}

// bindingDTO — привязка канала без адреса.
type bindingDTO struct {
	Channel    string  `json:"channel"`
	Status     string  `json:"status"`
	VerifiedAt *string `json:"verified_at"`
	RevokedAt  *string `json:"revoked_at"`
}

// bindingsResponse — список привязок получателя.
type bindingsResponse struct {
	Bindings []bindingDTO `json:"bindings"`
}

// telegramStartResponse — выпущенная ссылка привязки.
type telegramStartResponse struct {
	DeepLink  string `json:"deep_link"`
	ExpiresAt string `json:"expires_at"`
	Status    string `json:"status"`
}

// newBindingDTO собирает привязку для ответа.
func newBindingDTO(binding ports.ChannelBindingRecord) bindingDTO {
	dto := bindingDTO{Channel: binding.Channel.String()}

	switch {
	case binding.RevokedAt != nil:
		dto.Status = domain.BindingStatusRevoked.String()
	case binding.VerifiedAt == nil:
		dto.Status = "pending"
	default:
		dto.Status = domain.BindingStatusActive.String()
	}

	if binding.VerifiedAt != nil {
		dto.VerifiedAt = momentPointer(*binding.VerifiedAt)
	}
	if binding.RevokedAt != nil {
		dto.RevokedAt = momentPointer(*binding.RevokedAt)
	}

	return dto
}

// momentPointer форматирует момент времени для ответа.
func momentPointer(value time.Time) *string {
	moment := value.UTC().Format(time.RFC3339)
	return &moment
}

// parseInt64 разбирает целое число.
func parseInt64(value string) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(value), 10, 64)
}
