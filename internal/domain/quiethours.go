package domain

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
	// Часовые пояса встроены в бинарник: расчёт тихих часов не зависит
	// от наличия zoneinfo в окружении.
	_ "time/tzdata"
)

var quietHoursTimePattern = regexp.MustCompile(`^(?:[01]\d|2[0-3]):[0-5]\d$`)

// QuietHours — окно тихих часов получателя.
type QuietHours struct {
	from     string
	to       string
	timezone string
	location *time.Location
}

// NewQuietHours проверяет и создаёт окно тихих часов.
func NewQuietHours(from, to, timezone string) (QuietHours, error) {
	if !quietHoursTimePattern.MatchString(from) || !quietHoursTimePattern.MatchString(to) {
		return QuietHours{}, fmt.Errorf("%w: время окна %q-%q", ErrPreferenceInvalidQuietHours, from, to)
	}
	if from == to {
		return QuietHours{}, fmt.Errorf("%w: окно нулевой длины %q", ErrPreferenceInvalidQuietHours, from)
	}

	zone := timezone
	if zone == "" {
		return QuietHours{}, fmt.Errorf("%w: пустой часовой пояс", ErrPreferenceInvalidQuietHours)
	}

	location, err := time.LoadLocation(zone)
	if err != nil {
		return QuietHours{}, fmt.Errorf("%w: часовой пояс %q", ErrPreferenceInvalidQuietHours, timezone)
	}

	return QuietHours{from: from, to: to, timezone: zone, location: location}, nil
}

// Valid сообщает, что окно создано конструктором.
func (q QuietHours) Valid() bool { return q.location != nil }

// From возвращает начало окна в формате HH:MM.
func (q QuietHours) From() string { return q.from }

// To возвращает конец окна в формате HH:MM.
func (q QuietHours) To() string { return q.to }

// Timezone возвращает часовой пояс окна.
func (q QuietHours) Timezone() string { return q.timezone }

// DeferredUntil возвращает момент окончания окна, если now попадает в него.
//
// Начало окна включительно, конец — исключающая граница. Окно через полночь
// проверяется двумя интервалами текущих и следующих суток.
func (q QuietHours) DeferredUntil(now time.Time) (time.Time, bool) {
	if q.location == nil || now.IsZero() {
		return time.Time{}, false
	}

	fromMinutes := minutesOfDay(q.from)
	toMinutes := minutesOfDay(q.to)

	local := now.In(q.location)
	nowMinutes := local.Hour()*60 + local.Minute()
	end := time.Date(local.Year(), local.Month(), local.Day(), toMinutes/60, toMinutes%60, 0, 0, q.location)

	if fromMinutes < toMinutes {
		if nowMinutes >= fromMinutes && nowMinutes < toMinutes {
			return end.UTC(), true
		}
		return time.Time{}, false
	}

	if nowMinutes >= fromMinutes {
		return end.AddDate(0, 0, 1).UTC(), true
	}
	if nowMinutes < toMinutes {
		return end.UTC(), true
	}
	return time.Time{}, false
}

func minutesOfDay(value string) int {
	hour, err := strconv.Atoi(value[:2])
	if err != nil {
		return 0
	}
	minute, err := strconv.Atoi(value[3:])
	if err != nil {
		return 0
	}
	return hour*60 + minute
}
