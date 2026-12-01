package domain

import (
	"fmt"
	"math"
	"time"
)

// Rand — источник случайности для разброса задержек.
type Rand interface {
	// Float64 возвращает значение в диапазоне [0, 1).
	Float64() float64
}

// Backoff — расписание повторов отправки.
type Backoff struct {
	Delays      []time.Duration
	MaxAttempts int
	JitterRatio float64
	Random      Rand
}

// DefaultBackoff возвращает расписание 10/30/60/120/300 секунд.
func DefaultBackoff(random Rand) Backoff {
	return Backoff{
		Delays: []time.Duration{
			10 * time.Second,
			30 * time.Second,
			60 * time.Second,
			120 * time.Second,
			300 * time.Second,
		},
		MaxAttempts: 5,
		JitterRatio: 0.2,
		Random:      random,
	}
}

// NewBackoff проверяет и создаёт расписание повторов.
func NewBackoff(delays []time.Duration, maxAttempts int, jitterRatio float64, random Rand) (Backoff, error) {
	if len(delays) == 0 {
		return Backoff{}, fmt.Errorf("%w: пустой ряд задержек", ErrInvalidValue)
	}
	for _, delay := range delays {
		if delay <= 0 {
			return Backoff{}, fmt.Errorf("%w: задержка %s", ErrInvalidValue, delay)
		}
	}
	if maxAttempts < 1 {
		return Backoff{}, fmt.Errorf("%w: предел попыток %d", ErrInvalidValue, maxAttempts)
	}
	if jitterRatio < 0 || jitterRatio > 1 {
		return Backoff{}, fmt.Errorf("%w: доля разброса %f", ErrInvalidValue, jitterRatio)
	}

	return Backoff{
		Delays:      append([]time.Duration(nil), delays...),
		MaxAttempts: maxAttempts,
		JitterRatio: jitterRatio,
		Random:      random,
	}, nil
}

// DelayFor возвращает задержку перед попыткой с номером attempt (с единицы).
func (b Backoff) DelayFor(attempt int) time.Duration {
	if attempt <= 0 || len(b.Delays) == 0 {
		return 0
	}

	index := attempt - 1
	if index >= len(b.Delays) {
		index = len(b.Delays) - 1
	}
	base := b.Delays[index]

	if b.JitterRatio <= 0 || b.Random == nil {
		return base
	}

	fraction := b.Random.Float64()
	if fraction < 0 {
		fraction = 0
	}
	if fraction >= 1 {
		fraction = math.Nextafter(1, 0)
	}

	return base + time.Duration(math.Round(float64(base)*b.JitterRatio*fraction))
}

// Exhausted сообщает, что предел попыток исчерпан.
func (b Backoff) Exhausted(attemptsMade int) bool {
	return attemptsMade >= b.MaxAttempts
}

// NextAttemptAt вычисляет момент следующей попытки.
//
// Пауза, назначенная провайдером, имеет приоритет над рядом задержек.
// Второй результат — false, если попытки исчерпаны.
func (b Backoff) NextAttemptAt(now time.Time, attemptsMade int, providerRetryAfter *time.Time) (time.Time, bool) {
	if b.Exhausted(attemptsMade) {
		return time.Time{}, false
	}

	attempt := attemptsMade
	if attempt < 1 {
		attempt = 1
	}
	at := now.Add(b.DelayFor(attempt))

	if providerRetryAfter != nil && providerRetryAfter.After(now) {
		at = *providerRetryAfter
	}
	return at, true
}
