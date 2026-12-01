package http

import (
	"context"

	"github.com/sergey126992/courier-notifier/internal/app/channels"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// NotificationJournal — чтение журнала уведомлений для служебного интерфейса.
type NotificationJournal interface {
	ListPage(ctx context.Context, q ports.Querier, filter ports.NotificationPageFilter) ([]domain.Notification, error)
}

// PushJournal — чтение журнала push.
type PushJournal interface {
	List(ctx context.Context, q ports.Querier, beforeID *int64, limit int) ([]ports.PushRecord, error)
}

// DlqJournal — чтение очереди отказов.
type DlqJournal interface {
	ListPage(ctx context.Context, q ports.Querier, filter ports.DlqPageFilter) ([]ports.DlqRecord, error)
}

// NotificationRetrier — ручной повтор строки журнала.
type NotificationRetrier interface {
	RetryManually(ctx context.Context, id domain.NotificationID) (domain.Notification, error)
}

// DlqReplayer — повтор записи очереди отказов.
type DlqReplayer interface {
	Replay(ctx context.Context, id int64) (ports.DlqRecord, error)
}

// PreferencesService — действующие настройки получателя и сохранение набора.
type PreferencesService interface {
	Effective(ctx context.Context, recipientID domain.RecipientID, role *domain.RecipientRole) ([]domain.EffectivePreference, error)
	Save(ctx context.Context, recipientID domain.RecipientID, rows []domain.PreferenceRequest, role *domain.RecipientRole) ([]domain.EffectivePreference, error)
}

// BindingService — привязка канала Telegram.
type BindingService interface {
	Start(ctx context.Context, userID domain.RecipientID) (channels.LinkStart, error)
	Confirm(ctx context.Context, token, chatID string) (ports.ChannelBindingRecord, error)
	Revoke(ctx context.Context, userID domain.RecipientID) error
	Bindings(ctx context.Context, userID domain.RecipientID) ([]ports.ChannelBindingRecord, error)
	Pending(ctx context.Context, userID domain.RecipientID) (bool, error)
}

// DeviceService — токены устройств.
type DeviceService interface {
	Register(ctx context.Context, input channels.DeviceInput) (channels.DeviceTokenView, bool, error)
	RevokeByID(ctx context.Context, id int64) (channels.DeviceTokenView, bool, error)
}

// WebhookOutcome — итог приёма апдейта бота.
//
// Транспорт не знает конкретный клиент Telegram: ему достаточно признака
// «секрет не совпал».
type WebhookOutcome struct {
	// Forbidden — секрет заголовка не совпал: апдейт отброшен.
	Forbidden bool
}

// WebhookHandler — приём апдейтов бота по секрету.
type WebhookHandler interface {
	Serve(ctx context.Context, secretHeader string, body []byte) WebhookOutcome
}
