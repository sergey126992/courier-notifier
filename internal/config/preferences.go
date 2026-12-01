package config

import (
	"slices"
	"strings"
	"time"

	"github.com/sergey126992/courier-notifier/internal/domain"
)

// Имена переменных окружения настроек получателя и цепочки каналов.
const (
	EnvChannelPriority      = "NOTIFIER_CHANNEL_PRIORITY"
	EnvMaxFallbackDepth     = "NOTIFIER_MAX_FALLBACK_DEPTH"
	EnvFallbackErrorCodes   = "NOTIFIER_FALLBACK_ERROR_CODES"
	EnvQuietHoursChannels   = "NOTIFIER_QUIET_HOURS_CHANNELS"
	EnvCriticalEventTypes   = "NOTIFIER_CRITICAL_EVENT_TYPES"
	EnvDefaultQuietTimezone = "NOTIFIER_DEFAULT_QUIET_TIMEZONE"
	EnvSenderEventTypes     = "NOTIFIER_SENDER_EVENT_TYPES"
	EnvCourierEventTypes    = "NOTIFIER_COURIER_EVENT_TYPES"
	EnvDispatcherEventTypes = "NOTIFIER_DISPATCHER_EVENT_TYPES"
	EnvAdminEventTypes      = "NOTIFIER_ADMIN_EVENT_TYPES"
)

// Безопасные значения по умолчанию: цепочка push → telegram → email и окно M12.
const (
	defaultChannelPriority    = "push,telegram,email"
	defaultMaxFallbackDepth   = 3
	defaultFallbackErrorCodes = "NOTIFICATION_CHANNEL_UNAVAILABLE,NOTIFICATION_PROVIDER_REJECTED," +
		"TELEGRAM_CHAT_NOT_FOUND,TELEGRAM_REQUEST_REJECTED," +
		"NOTIFICATION_DEVICE_UNREGISTERED,NOTIFICATION_PUSH_TOKEN_MISSING,PUSH_PROVIDER_REJECTED"
	defaultQuietHoursChannels   = "push,telegram"
	defaultCriticalEventTypes   = "order.delivered,order.failed"
	defaultQuietTimezone        = "Europe/Moscow"
	defaultSenderEventTypes     = "order.created,order.assigned,order.picked_up,order.delivered,order.failed,order.cancelled"
	defaultCourierEventTypes    = "order.assigned,order.cancelled"
	defaultDispatcherEventTypes = ""
	defaultAdminEventTypes      = ""
)

// PreferencesConfig — настройки получателя, цепочка каналов и тихие часы.
type PreferencesConfig struct {
	// ChannelPriority — порядок каналов цепочки; email всегда последний.
	ChannelPriority []domain.Channel
	// MaxFallbackDepth — предел числа строк цепочки замещения.
	MaxFallbackDepth int
	// FallbackErrorCodes — коды детерминированного отказа, после которых
	// создаётся строка следующего канала.
	FallbackErrorCodes []domain.ErrorCode
	// QuietHoursChannels — каналы, отправка которых откладывается окном.
	QuietHoursChannels []domain.Channel
	// CriticalEventTypes — события, которые окно тихих часов не откладывает.
	CriticalEventTypes []domain.EventType
	// DefaultQuietTimezone — таймзона окна по умолчанию.
	DefaultQuietTimezone string
	// EventTypesByRole — типы событий, доступные роли получателя.
	EventTypesByRole map[domain.RecipientRole][]domain.EventType
}

// Rules собирает правило домена из наборов типов событий по ролям.
func (p PreferencesConfig) Rules() (domain.PreferenceRules, error) {
	return domain.NewPreferenceRules(p.EventTypesByRole, p.CriticalEventTypes)
}

// DispatchRules собирает правила тихих часов и критичных событий.
func (p PreferencesConfig) DispatchRules() (domain.DispatchRules, error) {
	return domain.NewDispatchRules(p.CriticalEventTypes, p.QuietHoursChannels)
}

// AllowedEventTypes возвращает типы событий роли, а без роли — объединение наборов.
func (p PreferencesConfig) AllowedEventTypes(role domain.RecipientRole) []domain.EventType {
	if role != "" {
		return slices.Clone(p.EventTypesByRole[role])
	}

	var types []domain.EventType
	for _, candidate := range []domain.RecipientRole{
		domain.RecipientRoleSender,
		domain.RecipientRoleCourier,
		domain.RecipientRoleDispatcher,
		domain.RecipientRoleAdmin,
	} {
		for _, eventType := range p.EventTypesByRole[candidate] {
			if !slices.Contains(types, eventType) {
				types = append(types, eventType)
			}
		}
	}

	return types
}

// IsQuietHoursChannel сообщает, что отправка канала откладывается окном.
func (p PreferencesConfig) IsQuietHoursChannel(channel domain.Channel) bool {
	return channel != domain.ChannelEmail && slices.Contains(p.QuietHoursChannels, channel)
}

// IsCriticalEvent сообщает, что событие критично и окном не откладывается.
func (p PreferencesConfig) IsCriticalEvent(eventType domain.EventType) bool {
	return slices.Contains(p.CriticalEventTypes, eventType)
}

// IsFallbackCode сообщает, что отказ с кодом запускает замещение канала.
func (p PreferencesConfig) IsFallbackCode(code domain.ErrorCode) bool {
	return slices.Contains(p.FallbackErrorCodes, code)
}

// preferences читает настройки получателя и цепочку каналов.
func (r *reader) preferences() PreferencesConfig {
	preferences := PreferencesConfig{
		ChannelPriority:      r.channelsList(EnvChannelPriority, defaultChannelPriority),
		MaxFallbackDepth:     r.intAtLeast(EnvMaxFallbackDepth, defaultMaxFallbackDepth, 1),
		FallbackErrorCodes:   r.errorCodes(EnvFallbackErrorCodes, defaultFallbackErrorCodes),
		QuietHoursChannels:   r.channelsList(EnvQuietHoursChannels, defaultQuietHoursChannels),
		CriticalEventTypes:   r.eventTypes(EnvCriticalEventTypes, defaultCriticalEventTypes),
		DefaultQuietTimezone: r.brokerName(EnvDefaultQuietTimezone, defaultQuietTimezone),
		EventTypesByRole: map[domain.RecipientRole][]domain.EventType{
			domain.RecipientRoleSender:     r.eventTypes(EnvSenderEventTypes, defaultSenderEventTypes),
			domain.RecipientRoleCourier:    r.eventTypes(EnvCourierEventTypes, defaultCourierEventTypes),
			domain.RecipientRoleDispatcher: r.eventTypes(EnvDispatcherEventTypes, defaultDispatcherEventTypes),
			domain.RecipientRoleAdmin:      r.eventTypes(EnvAdminEventTypes, defaultAdminEventTypes),
		},
	}

	// Email обязан идти последним: письмо — резервный канал доставки.
	emailLast := make([]domain.Channel, 0, len(preferences.ChannelPriority)+1)
	for _, channel := range preferences.ChannelPriority {
		if channel != domain.ChannelEmail {
			emailLast = append(emailLast, channel)
		}
	}
	if !slices.Contains(preferences.ChannelPriority, domain.ChannelEmail) {
		r.problem(EnvChannelPriority, "порядок каналов должен содержать email")
	} else if preferences.ChannelPriority[len(preferences.ChannelPriority)-1] != domain.ChannelEmail {
		r.problem(EnvChannelPriority, "email должен идти последним в порядке каналов")
	}
	emailLast = append(emailLast, domain.ChannelEmail)
	preferences.ChannelPriority = emailLast

	if slices.Contains(preferences.QuietHoursChannels, domain.ChannelEmail) {
		r.problem(EnvQuietHoursChannels, "email не откладывается тихими часами")
		preferences.QuietHoursChannels = slices.DeleteFunc(preferences.QuietHoursChannels, func(channel domain.Channel) bool {
			return channel == domain.ChannelEmail
		})
	}

	if _, err := time.LoadLocation(preferences.DefaultQuietTimezone); err != nil {
		r.problem(EnvDefaultQuietTimezone, "ожидается идентификатор часового пояса, например Europe/Moscow")
	}

	if _, err := preferences.Rules(); err != nil {
		r.problem(EnvCriticalEventTypes, "набор типов событий недопустим")
	}

	if _, err := preferences.DispatchRules(); err != nil {
		r.problem(EnvCriticalEventTypes, "правила тихих часов недопустимы")
	}

	return preferences
}

// errorCodes читает список кодов причин через запятую.
func (r *reader) errorCodes(name, fallback string) []domain.ErrorCode {
	raw := strings.TrimSpace(r.raw(name))
	if raw == "" {
		raw = fallback
	}

	values := make([]domain.ErrorCode, 0)

	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}

		code := domain.ErrorCode(item)
		if !code.Valid() {
			r.problem(name, "ожидается список известных кодов причин через запятую")
			continue
		}
		if !slices.Contains(values, code) {
			values = append(values, code)
		}
	}

	return values
}

// eventTypes читает список типов событий через запятую.
func (r *reader) eventTypes(name, fallback string) []domain.EventType {
	raw := strings.TrimSpace(r.raw(name))
	if raw == "" {
		raw = fallback
	}

	values := make([]domain.EventType, 0)

	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}

		eventType, err := domain.ParseEventType(item)
		if err != nil {
			r.problem(name, "ожидается список известных типов событий через запятую")
			continue
		}
		if !slices.Contains(values, eventType) {
			values = append(values, eventType)
		}
	}

	return values
}
