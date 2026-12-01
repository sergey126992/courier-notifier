package preferences

import (
	"context"
	"slices"

	"github.com/sergey126992/courier-notifier/internal/app"
	"github.com/sergey126992/courier-notifier/internal/domain"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Service — сценарий настроек получателя.
type Service struct {
	// Transactions — менеджер транзакций записи набора.
	Transactions ports.TxBeginner
	// Queries — база для чтения действующих настроек.
	Queries ports.Querier
	// Preferences — хранилище настроек.
	Preferences ports.PreferenceRepository
	// Policy — матрица каналов: единственный источник значения по умолчанию.
	Policy domain.Policy
	// Rules — доступные роли типы событий и критичные события.
	Rules domain.PreferenceRules
	// Enabled — каналы, включённые в окружении.
	Enabled domain.ChannelSet
	// DefaultLocale — язык текстов по умолчанию.
	DefaultLocale domain.Locale
}

// Effective возвращает действующие настройки с пометкой источника.
//
// Строка без сохранённой настройки помечена как значение по умолчанию,
// строка с пустым набором каналов — как «не уведомлять». Необязательная
// роль сужает выдачу до типов событий этой роли.
func (s *Service) Effective(ctx context.Context, recipientID domain.RecipientID, role *domain.RecipientRole) ([]domain.EffectivePreference, error) {
	saved, err := s.Preferences.ListByUser(ctx, s.Queries, recipientID)
	if err != nil {
		return nil, err
	}

	allowed := s.allowed(role)
	stored := make(map[domain.EventType]domain.Preference, len(saved))
	for _, preference := range saved {
		stored[preference.EventType] = preference
	}

	preferences := make([]domain.EffectivePreference, 0, len(stored)+len(s.Policy.EventTypes()))
	shown := make(map[domain.EventType]struct{}, len(stored))

	for _, eventType := range s.Policy.EventTypes() {
		if !slices.Contains(allowed, eventType) {
			continue
		}

		shown[eventType] = struct{}{}

		if preference, ok := stored[eventType]; ok {
			preferences = append(preferences, s.effectiveOf(preference))
			continue
		}

		preferences = append(preferences, domain.EffectivePreference{
			EventType: eventType,
			Channels:  s.Policy.DefaultChannels(eventType, s.Enabled),
			Source:    domain.PreferenceSourceDefault,
			Locale:    s.DefaultLocale,
			Critical:  s.Rules.IsCritical(eventType),
		})
	}

	// Сохранённый тип события, которого нет в матрице, не теряется:
	// строка показывается как настройка получателя.
	for _, preference := range saved {
		if _, ok := shown[preference.EventType]; ok {
			continue
		}
		if !slices.Contains(allowed, preference.EventType) {
			continue
		}
		preferences = append(preferences, s.effectiveOf(preference))
	}

	return preferences, nil
}

// Save проверяет набор целиком и сохраняет его одной транзакцией.
//
// При любом нарушении не сохраняется ни одна строка: возвращается ошибка
// со списком всех проблем. Сброс строки удаляет её и возвращает значение
// матрицы. Изменение настроек не пересчитывает уже созданные уведомления.
func (s *Service) Save(ctx context.Context, recipientID domain.RecipientID, rows []domain.PreferenceRequest, role *domain.RecipientRole) ([]domain.EffectivePreference, error) {
	validated, err := domain.ValidatePreferences(recipientID, rows, s.allowed(role), s.Rules, s.Enabled)
	if err != nil {
		return nil, err
	}

	err = app.WithinTransaction(ctx, s.Transactions, func(ctx context.Context, tx ports.Tx) error {
		for _, row := range validated {
			if row.Reset {
				if deleteErr := s.Preferences.Delete(ctx, tx, recipientID, row.Preference.EventType); deleteErr != nil {
					return deleteErr
				}
				continue
			}

			if _, upsertErr := s.Preferences.Upsert(ctx, tx, row.Preference); upsertErr != nil {
				return upsertErr
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return s.Effective(ctx, recipientID, role)
}

// allowed возвращает доступные типы событий роли или объединение наборов.
func (s *Service) allowed(role *domain.RecipientRole) []domain.EventType {
	if role != nil {
		return s.Rules.AllowedEventTypes(*role)
	}

	return s.Rules.AllEventTypes()
}

// effectiveOf собирает действующую строку сохранённой настройки.
func (s *Service) effectiveOf(preference domain.Preference) domain.EffectivePreference {
	source := domain.PreferenceSourceUser
	if len(preference.Channels) == 0 {
		source = domain.PreferenceSourceEmpty
	}

	return domain.EffectivePreference{
		EventType:  preference.EventType,
		Channels:   slices.Clone(preference.Channels),
		Source:     source,
		QuietHours: preference.QuietHours,
		Locale:     preference.Locale,
		Critical:   s.Rules.IsCritical(preference.EventType),
	}
}
