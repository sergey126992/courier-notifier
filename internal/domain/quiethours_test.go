package domain

import (
	"errors"
	"testing"
	"time"
)

func TestNewQuietHours(t *testing.T) {
	t.Parallel()

	quietHours := mustQuietHours(t, "09:00", "18:00", "Europe/Moscow")
	if !quietHours.Valid() || quietHours.From() != "09:00" || quietHours.To() != "18:00" || quietHours.Timezone() != "Europe/Moscow" {
		t.Errorf("окно создано неверно: %+v", quietHours)
	}

	cases := []struct {
		name     string
		from     string
		to       string
		timezone string
	}{
		{"формат начала", "9:00", "18:00", "UTC"},
		{"формат конца", "09:00", "24:00", "UTC"},
		{"нулевая длина", "09:00", "09:00", "UTC"},
		{"пустой пояс", "09:00", "18:00", ""},
		{"неизвестный пояс", "09:00", "18:00", "Mars/Olympus"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if _, err := NewQuietHours(testCase.from, testCase.to, testCase.timezone); !errors.Is(err, ErrPreferenceInvalidQuietHours) {
				t.Errorf("окно должно отклоняться: %v", err)
			}
		})
	}

	var zero QuietHours
	if zero.Valid() {
		t.Error("нулевое окно не должно быть допустимым")
	}
	if _, ok := zero.DeferredUntil(time.Date(2026, time.November, 22, 10, 0, 0, 0, time.UTC)); ok {
		t.Error("нулевое окно не должно откладывать отправку")
	}
}

func TestQuietHoursDeferredUntil(t *testing.T) {
	t.Parallel()

	moscow, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatalf("нет часового пояса Europe/Moscow: %v", err)
	}

	daily := mustQuietHours(t, "09:00", "18:00", "Europe/Moscow")
	overnight := mustQuietHours(t, "22:00", "07:00", "Europe/Moscow")

	cases := []struct {
		name       string
		quietHours QuietHours
		now        time.Time
		expected   time.Time
		deferred   bool
	}{
		{
			name:       "внутри дневного окна",
			quietHours: daily,
			now:        time.Date(2026, 11, 22, 10, 0, 0, 0, moscow),
			expected:   time.Date(2026, 11, 22, 18, 0, 0, 0, moscow).UTC(),
			deferred:   true,
		},
		{
			name:       "ровно в начале окна",
			quietHours: daily,
			now:        time.Date(2026, 11, 22, 9, 0, 0, 0, moscow),
			expected:   time.Date(2026, 11, 22, 18, 0, 0, 0, moscow).UTC(),
			deferred:   true,
		},
		{
			name:       "ровно в конце окна",
			quietHours: daily,
			now:        time.Date(2026, 11, 22, 18, 0, 0, 0, moscow),
			deferred:   false,
		},
		{
			name:       "до начала окна",
			quietHours: daily,
			now:        time.Date(2026, 11, 22, 8, 59, 0, 0, moscow),
			deferred:   false,
		},
		{
			name:       "через полночь после начала",
			quietHours: overnight,
			now:        time.Date(2026, 11, 22, 23, 30, 0, 0, moscow),
			expected:   time.Date(2026, 11, 23, 7, 0, 0, 0, moscow).UTC(),
			deferred:   true,
		},
		{
			name:       "через полночь до окончания",
			quietHours: overnight,
			now:        time.Date(2026, 11, 23, 3, 0, 0, 0, moscow),
			expected:   time.Date(2026, 11, 23, 7, 0, 0, 0, moscow).UTC(),
			deferred:   true,
		},
		{
			name:       "через полночь ровно в конце",
			quietHours: overnight,
			now:        time.Date(2026, 11, 23, 7, 0, 0, 0, moscow),
			deferred:   false,
		},
		{
			name:       "через полночь днём",
			quietHours: overnight,
			now:        time.Date(2026, 11, 23, 12, 0, 0, 0, moscow),
			deferred:   false,
		},
		{
			name:       "момент в UTC",
			quietHours: daily,
			now:        time.Date(2026, 11, 22, 7, 0, 0, 0, time.UTC),
			expected:   time.Date(2026, 11, 22, 15, 0, 0, 0, time.UTC),
			deferred:   true,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got, ok := testCase.quietHours.DeferredUntil(testCase.now)
			if ok != testCase.deferred {
				t.Fatalf("DeferredUntil = %v, ожидалось %v", ok, testCase.deferred)
			}
			if ok && !got.Equal(testCase.expected) {
				t.Errorf("момент = %s, ожидался %s", got, testCase.expected)
			}
		})
	}

	if _, ok := daily.DeferredUntil(time.Time{}); ok {
		t.Error("нулевой момент не должен попадать в окно")
	}
}
