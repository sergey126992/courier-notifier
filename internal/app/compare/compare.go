// Package compare сверяет журналы двух сервисов по одному набору событий.
//
// Ключ сравнения — пара «событие, получатель» и канал: шаблон и статус
// сравниваются как значения. В отчёт попадают только идентификаторы и
// технические поля: адресов, телефонов и токенов в нём нет по построению.
package compare

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// Class — класс расхождения журналов.
type Class string

// Классы расхождений: по ним видно, что именно разошлось.
const (
	// ClassMissing — строка есть только в прежнем журнале.
	ClassMissing Class = "missing"
	// ClassUnexpected — строка есть только в новом журнале.
	ClassUnexpected Class = "unexpected"
	// ClassPolicy — получатель уведомлён в прежнем журнале, но новый сервис
	// выбрал другой набор каналов.
	ClassPolicy Class = "policy"
	// ClassDedup — по ключу больше одной строки: дедупликация разошлась.
	ClassDedup Class = "dedup"
	// ClassTemplate — разошёлся шаблон пары «событие — канал».
	ClassTemplate Class = "template"
	// ClassStatus — разошёлся статус строки.
	ClassStatus Class = "status"
)

// classes — устойчивый порядок вывода классов.
var classes = []Class{
	ClassMissing,
	ClassUnexpected,
	ClassPolicy,
	ClassDedup,
	ClassTemplate,
	ClassStatus,
}

// Row — строка журнала в снимке для сравнения: без персональных данных.
type Row struct {
	// NotificationID — идентификатор строки в своей базе.
	NotificationID int64
	// EventID — идентификатор исходного события.
	EventID string
	// RecipientID — идентификатор получателя.
	RecipientID int64
	// Channel — канал доставки.
	Channel string
	// Template — шаблон пары «событие — канал».
	Template string
	// Status — состояние строки журнала.
	Status string
}

// Key — ключ сравнения журналов.
type Key struct {
	// EventID — идентификатор события.
	EventID string
	// RecipientID — идентификатор получателя.
	RecipientID int64
	// Channel — канал доставки.
	Channel string
}

// String возвращает ключ в техническом виде без персональных данных.
func (k Key) String() string {
	return fmt.Sprintf("%s/%d/%s", k.EventID, k.RecipientID, k.Channel)
}

// Difference — одно расхождение журналов.
type Difference struct {
	// Class — класс расхождения.
	Class Class
	// Key — ключ, по которому сравнивались строки.
	Key Key
	// PrimaryID и SecondaryID — идентификаторы строк в двух базах.
	PrimaryID   int64
	SecondaryID int64
	// PrimaryStatus и SecondaryStatus — состояния строк.
	PrimaryStatus   string
	SecondaryStatus string
	// PrimaryTemplate и SecondaryTemplate — шаблоны строк.
	PrimaryTemplate   string
	SecondaryTemplate string
	// Detail — краткое техническое пояснение без персональных данных.
	Detail string
}

// Report — итог сравнения журналов.
type Report struct {
	// GeneratedAt — момент сравнения.
	GeneratedAt time.Time
	// PrimaryRows и SecondaryRows — число прочитанных строк.
	PrimaryRows   int
	SecondaryRows int
	// Differences — расхождения в устойчивом порядке.
	Differences []Difference
	// Summary — число расхождений по классам.
	Summary map[Class]int
	// Limit — предел чтения строк на базу.
	Limit int
}

// Matched сообщает, что журналы совпали.
func (r Report) Matched() bool {
	return len(r.Differences) == 0
}

// Source — источник строк журнала одной базы.
type Source interface {
	// Rows читает строки журнала в порядке идентификаторов.
	Rows(ctx context.Context, limit int) ([]Row, error)
}

// Options — настройки сравнения.
type Options struct {
	// Primary — журнал прежнего сервиса.
	Primary Source
	// Secondary — журнал нового сервиса.
	Secondary Source
	// Limit — предел чтения строк на базу; ноль берёт предел по умолчанию.
	Limit int
	// Now подменяет часы в проверках.
	Now func() time.Time
}

// defaultLimit ограничивает чтение, если предел не задан.
const defaultLimit = 1000

// Run сравнивает журналы двух сервисов.
func Run(ctx context.Context, options Options) (Report, error) {
	if options.Primary == nil || options.Secondary == nil {
		return Report{}, fmt.Errorf("сравнение журналов: не заданы источники")
	}

	limit := options.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}

	primaryRows, err := options.Primary.Rows(ctx, limit)
	if err != nil {
		return Report{}, fmt.Errorf("журнал прежнего сервиса: %w", err)
	}
	secondaryRows, err := options.Secondary.Rows(ctx, limit)
	if err != nil {
		return Report{}, fmt.Errorf("журнал нового сервиса: %w", err)
	}

	report := Report{
		GeneratedAt:   now().UTC(),
		PrimaryRows:   len(primaryRows),
		SecondaryRows: len(secondaryRows),
		Limit:         limit,
		Summary:       make(map[Class]int, len(classes)),
	}

	primaryIndex := indexByKey(primaryRows)
	secondaryIndex := indexByKey(secondaryRows)

	reported := make(map[Key]bool, len(primaryIndex)+len(secondaryIndex))

	for _, key := range sortedKeys(primaryIndex) {
		primaryGroup := primaryIndex[key]
		secondaryGroup := secondaryIndex[key]

		if len(secondaryGroup) == 0 {
			class := classifyMissing(key, secondaryIndex)
			report.add(Difference{
				Class:           class,
				Key:             key,
				PrimaryID:       primaryGroup[0].NotificationID,
				PrimaryStatus:   primaryGroup[0].Status,
				PrimaryTemplate: primaryGroup[0].Template,
				Detail:          "строка отсутствует в новом журнале",
			})
			reported[key] = true

			continue
		}

		report.compareGroup(key, primaryGroup, secondaryGroup)
		reported[key] = true
	}

	for _, key := range sortedKeys(secondaryIndex) {
		if reported[key] {
			continue
		}

		group := secondaryIndex[key]
		report.add(Difference{
			Class:             ClassUnexpected,
			Key:               key,
			SecondaryID:       group[0].NotificationID,
			SecondaryStatus:   group[0].Status,
			SecondaryTemplate: group[0].Template,
			Detail:            "строка есть только в новом журнале",
		})
	}

	return report, nil
}

// compareGroup сравнивает строки одного ключа.
func (r *Report) compareGroup(key Key, primary, secondary []Row) {
	if len(primary) > 1 || len(secondary) > 1 {
		r.add(Difference{
			Class:             ClassDedup,
			Key:               key,
			PrimaryID:         primary[0].NotificationID,
			SecondaryID:       secondary[0].NotificationID,
			PrimaryStatus:     primary[0].Status,
			SecondaryStatus:   secondary[0].Status,
			PrimaryTemplate:   primary[0].Template,
			SecondaryTemplate: secondary[0].Template,
			Detail:            fmt.Sprintf("строк по ключу: %d и %d", len(primary), len(secondary)),
		})

		return
	}

	if primary[0].Template != secondary[0].Template {
		r.add(Difference{
			Class:             ClassTemplate,
			Key:               key,
			PrimaryID:         primary[0].NotificationID,
			SecondaryID:       secondary[0].NotificationID,
			PrimaryStatus:     primary[0].Status,
			SecondaryStatus:   secondary[0].Status,
			PrimaryTemplate:   primary[0].Template,
			SecondaryTemplate: secondary[0].Template,
			Detail:            "шаблон пары «событие — канал» разошёлся",
		})
	}

	if primary[0].Status != secondary[0].Status {
		r.add(Difference{
			Class:             ClassStatus,
			Key:               key,
			PrimaryID:         primary[0].NotificationID,
			SecondaryID:       secondary[0].NotificationID,
			PrimaryStatus:     primary[0].Status,
			SecondaryStatus:   secondary[0].Status,
			PrimaryTemplate:   primary[0].Template,
			SecondaryTemplate: secondary[0].Template,
			Detail:            "состояние строки разошлось",
		})
	}
}

// classifyMissing отличает отсутствие строки от расхождения политики каналов.
func classifyMissing(key Key, secondary map[Key][]Row) Class {
	for candidate := range secondary {
		if candidate.EventID == key.EventID && candidate.RecipientID == key.RecipientID {
			return ClassPolicy
		}
	}

	return ClassMissing
}

// add добавляет расхождение и увеличивает счётчик класса.
func (r *Report) add(difference Difference) {
	r.Differences = append(r.Differences, difference)
	r.Summary[difference.Class]++
}

// indexByKey группирует строки по ключу сравнения.
func indexByKey(rows []Row) map[Key][]Row {
	index := make(map[Key][]Row, len(rows))

	for _, row := range rows {
		key := Key{EventID: row.EventID, RecipientID: row.RecipientID, Channel: row.Channel}
		index[key] = append(index[key], row)
	}

	return index
}

// sortedKeys возвращает ключи в устойчивом порядке.
func sortedKeys(index map[Key][]Row) []Key {
	keys := make([]Key, 0, len(index))
	for key := range index {
		keys = append(keys, key)
	}

	sort.Slice(keys, func(left, right int) bool {
		if keys[left].EventID != keys[right].EventID {
			return keys[left].EventID < keys[right].EventID
		}
		if keys[left].RecipientID != keys[right].RecipientID {
			return keys[left].RecipientID < keys[right].RecipientID
		}

		return keys[left].Channel < keys[right].Channel
	})

	return keys
}

// Classes возвращает классы расхождений в устойчивом порядке.
func Classes() []Class {
	result := make([]Class, len(classes))
	copy(result, classes)

	return result
}
