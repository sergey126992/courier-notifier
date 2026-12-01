package domain

import (
	"fmt"
	"slices"
	"strings"
)

// Поля строки набора настроек, которые попадают в сообщение о нарушении.
const (
	PreferenceFieldEventType  = "event_type"
	PreferenceFieldChannels   = "channels"
	PreferenceFieldLocale     = "locale"
	PreferenceFieldQuietHours = "quiet_hours"
)

// PreferenceProblem — одно нарушение строки набора настроек.
//
// Строка набора названа номером, а не данными: персональных данных
// в сообщении нет.
type PreferenceProblem struct {
	// Row — номер строки набора, начиная с нуля.
	Row int
	// Field — поле строки, в котором найдено нарушение.
	Field string
	// Code — стабильный код причины.
	Code ErrorCode
	// Reason — пояснение без данных получателя.
	Reason string
}

// Error возвращает текст нарушения с номером строки и полем.
func (p PreferenceProblem) Error() string {
	return fmt.Sprintf("строка %d, поле %s: %s (%s)", p.Row+1, p.Field, p.Reason, p.Code)
}

// PreferenceProblems — все нарушения набора, найденные за один проход.
//
// Набор не сохраняется частично: пока есть хотя бы одно нарушение,
// не принимается ни одна строка.
type PreferenceProblems struct {
	Problems []PreferenceProblem
}

// Error перечисляет все нарушения набора.
func (e *PreferenceProblems) Error() string {
	var b strings.Builder
	b.WriteString("набор настроек не сохранён:")
	for _, problem := range e.Problems {
		b.WriteString("\n  - ")
		b.WriteString(problem.Error())
	}
	return b.String()
}

// Codes возвращает коды нарушений без повторов в порядке появления.
func (e *PreferenceProblems) Codes() []ErrorCode {
	codes := make([]ErrorCode, 0, len(e.Problems))
	for _, problem := range e.Problems {
		if !slices.Contains(codes, problem.Code) {
			codes = append(codes, problem.Code)
		}
	}
	return codes
}

// Has сообщает, что среди нарушений есть код.
func (e *PreferenceProblems) Has(code ErrorCode) bool {
	return slices.ContainsFunc(e.Problems, func(problem PreferenceProblem) bool {
		return problem.Code == code
	})
}

// PreferenceValues — окно тихих часов в том виде, в каком оно пришло в запросе.
type PreferenceValues struct {
	From     string
	To       string
	Timezone string
}

// PreferenceRequest — одна строка набора настроек из запроса.
type PreferenceRequest struct {
	EventType  EventType
	Channels   []Channel
	QuietHours *PreferenceValues
	Locale     string
	// Reset означает сброс строки к значению матрицы.
	Reset bool
}

// ValidatedPreference — проверенная строка набора.
type ValidatedPreference struct {
	// Preference — готовая настройка; для сброса заполнены только
	// получатель, тип события и локаль по умолчанию.
	Preference Preference
	// Reset — строку нужно удалить, а не сохранить.
	Reset bool
}

// PreferenceRules — какие типы событий доступны ролям и какие считаются критичными.
//
// Наборы приходят из конфигурации готовыми: домен не читает ни файлов,
// ни переменных окружения.
type PreferenceRules struct {
	allowed  map[RecipientRole][]EventType
	critical []EventType
}

// NewPreferenceRules проверяет наборы типов событий по ролям и критичные типы.
func NewPreferenceRules(allowedByRole map[RecipientRole][]EventType, critical []EventType) (PreferenceRules, error) {
	allowed := make(map[RecipientRole][]EventType, len(allowedByRole))

	for role, types := range allowedByRole {
		if !role.Valid() {
			return PreferenceRules{}, fmt.Errorf("%w: роль набора %q", ErrInvalidValue, role)
		}

		checked := make([]EventType, 0, len(types))
		for _, eventType := range types {
			if !eventType.Valid() {
				return PreferenceRules{}, fmt.Errorf("%w: тип события набора %q", ErrInvalidValue, eventType)
			}
			if !slices.Contains(checked, eventType) {
				checked = append(checked, eventType)
			}
		}

		allowed[role] = checked
	}

	for _, eventType := range critical {
		if !eventType.Valid() {
			return PreferenceRules{}, fmt.Errorf("%w: критичный тип события %q", ErrInvalidValue, eventType)
		}
	}

	return PreferenceRules{allowed: allowed, critical: slices.Clone(critical)}, nil
}

// AllowedEventTypes возвращает типы событий роли в порядке набора.
func (r PreferenceRules) AllowedEventTypes(role RecipientRole) []EventType {
	return slices.Clone(r.allowed[role])
}

// AllEventTypes возвращает объединение наборов ролей в порядке ролей.
func (r PreferenceRules) AllEventTypes() []EventType {
	var types []EventType

	for _, role := range recipientRoles {
		for _, eventType := range r.allowed[role] {
			if !slices.Contains(types, eventType) {
				types = append(types, eventType)
			}
		}
	}

	return types
}

// Allows сообщает, что тип события доступен роли.
func (r PreferenceRules) Allows(role RecipientRole, eventType EventType) bool {
	return slices.Contains(r.allowed[role], eventType)
}

// CriticalEventTypes возвращает критичные типы событий.
func (r PreferenceRules) CriticalEventTypes() []EventType { return slices.Clone(r.critical) }

// IsCritical сообщает, что событие критично: email у него не отключается,
// а окно тихих часов его не откладывает.
func (r PreferenceRules) IsCritical(eventType EventType) bool {
	return slices.Contains(r.critical, eventType)
}

// ValidatePreferences проверяет набор настроек целиком и ничего не сохраняет.
//
// allowed — типы событий, доступные запросу (набор роли или объединение наборов);
// enabled — включённые в окружении каналы. Нарушения собираются все сразу,
// поэтому код причины не зависит от порядка ключей в запросе.
func ValidatePreferences(
	recipientID RecipientID,
	rows []PreferenceRequest,
	allowed []EventType,
	rules PreferenceRules,
	enabled ChannelSet,
) ([]ValidatedPreference, error) {
	if !recipientID.Valid() {
		return nil, fmt.Errorf("%w: идентификатор получателя", ErrInvalidValue)
	}

	validated := make([]ValidatedPreference, 0, len(rows))
	problems := make([]PreferenceProblem, 0)

	for index, row := range rows {
		if !row.EventType.Valid() {
			problems = append(problems, PreferenceProblem{
				Row:    index,
				Field:  PreferenceFieldEventType,
				Code:   ErrorCodePreferenceInvalidEventType,
				Reason: "неизвестный тип события",
			})
			continue
		}

		if row.Reset {
			if !slices.Contains(allowed, row.EventType) {
				problems = append(problems, PreferenceProblem{
					Row:    index,
					Field:  PreferenceFieldEventType,
					Code:   ErrorCodePreferenceEventTypeNotAllowed,
					Reason: "тип события недоступен роли",
				})
				continue
			}

			validated = append(validated, ValidatedPreference{
				Preference: Preference{
					RecipientID: recipientID,
					EventType:   row.EventType,
					Locale:      DefaultLocale(),
				},
				Reset: true,
			})
			continue
		}

		channels := make([]Channel, 0, len(row.Channels))
		for _, channel := range row.Channels {
			if !channel.Valid() || !enabled.Contains(channel) {
				problems = append(problems, PreferenceProblem{
					Row:    index,
					Field:  PreferenceFieldChannels,
					Code:   ErrorCodePreferenceInvalidChannel,
					Reason: "канал недопустим или выключен",
				})
				continue
			}
			if !slices.Contains(channels, channel) {
				channels = append(channels, channel)
			}
		}

		locale := DefaultLocale()
		if strings.TrimSpace(row.Locale) != "" {
			locale = Locale(strings.ToLower(strings.TrimSpace(row.Locale)))
			if !locale.Valid() {
				problems = append(problems, PreferenceProblem{
					Row:    index,
					Field:  PreferenceFieldLocale,
					Code:   ErrorCodePreferenceInvalidLocale,
					Reason: "локаль не поддерживается",
				})
				locale = DefaultLocale()
			}
		}

		var quietHours *QuietHours
		if row.QuietHours != nil {
			values, err := NewQuietHours(row.QuietHours.From, row.QuietHours.To, row.QuietHours.Timezone)
			if err != nil {
				problems = append(problems, PreferenceProblem{
					Row:    index,
					Field:  PreferenceFieldQuietHours,
					Code:   ErrorCodePreferenceInvalidQuietHours,
					Reason: "окно тихих часов нарушает формат",
				})
			} else {
				quietHours = &values
			}
		}

		if !slices.Contains(allowed, row.EventType) {
			problems = append(problems, PreferenceProblem{
				Row:    index,
				Field:  PreferenceFieldEventType,
				Code:   ErrorCodePreferenceEventTypeNotAllowed,
				Reason: "тип события недоступен роли",
			})
			continue
		}

		critical := rules.IsCritical(row.EventType)
		if critical && !slices.Contains(channels, ChannelEmail) {
			problems = append(problems, PreferenceProblem{
				Row:    index,
				Field:  PreferenceFieldChannels,
				Code:   ErrorCodePreferenceCriticalChannel,
				Reason: "критичное событие требует email",
			})
		}

		validated = append(validated, ValidatedPreference{
			Preference: Preference{
				RecipientID: recipientID,
				EventType:   row.EventType,
				Channels:    channels,
				QuietHours:  quietHours,
				Locale:      locale,
				Critical:    critical,
			},
		})
	}

	if len(problems) > 0 {
		return nil, &PreferenceProblems{Problems: problems}
	}

	return validated, nil
}
