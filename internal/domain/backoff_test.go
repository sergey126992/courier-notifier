package domain

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestDefaultBackoff(t *testing.T) {
	t.Parallel()

	backoff := DefaultBackoff(fixedRand{value: 0})
	expected := []time.Duration{10 * time.Second, 30 * time.Second, 60 * time.Second, 120 * time.Second, 300 * time.Second}
	if !slices.Equal(backoff.Delays, expected) || backoff.MaxAttempts != 5 || backoff.JitterRatio != 0.2 {
		t.Errorf("расписание по умолчанию неверно: %+v", backoff)
	}
}

func TestBackoffDelayFor(t *testing.T) {
	t.Parallel()

	withoutJitter := DefaultBackoff(fixedRand{value: 0.5})
	withoutJitter.JitterRatio = 0

	expected := []time.Duration{10 * time.Second, 30 * time.Second, 60 * time.Second, 120 * time.Second, 300 * time.Second}
	for attempt, want := range expected {
		if got := withoutJitter.DelayFor(attempt + 1); got != want {
			t.Errorf("DelayFor(%d) = %s, ожидалось %s", attempt+1, got, want)
		}
	}
	if got := withoutJitter.DelayFor(6); got != 300*time.Second {
		t.Errorf("за пределом ряда задержка = %s", got)
	}
	if got := withoutJitter.DelayFor(0); got != 0 {
		t.Errorf("нулевая попытка даёт задержку %s", got)
	}

	jittered := DefaultBackoff(fixedRand{value: 0.5})
	expectedJittered := []time.Duration{11 * time.Second, 33 * time.Second, 66 * time.Second, 132 * time.Second, 330 * time.Second}
	for attempt, want := range expectedJittered {
		if got := jittered.DelayFor(attempt + 1); got != want {
			t.Errorf("DelayFor(%d) с разбросом = %s, ожидалось %s", attempt+1, got, want)
		}
	}

	minimum := DefaultBackoff(fixedRand{value: 0})
	if got := minimum.DelayFor(1); got != 10*time.Second {
		t.Errorf("минимальный разброс = %s", got)
	}
	maximum := DefaultBackoff(fixedRand{value: 0.999999})
	if got := maximum.DelayFor(1); got < 10*time.Second || got > 12*time.Second {
		t.Errorf("разброс вышел за 20%%: %s", got)
	}
	negative := DefaultBackoff(fixedRand{value: -1})
	if got := negative.DelayFor(1); got != 10*time.Second {
		t.Errorf("отрицательный разброс = %s", got)
	}
	tooBig := DefaultBackoff(fixedRand{value: 2})
	if got := tooBig.DelayFor(1); got != 12*time.Second {
		t.Errorf("разброс больше единицы = %s", got)
	}
	if got := (Backoff{}).DelayFor(1); got != 0 {
		t.Errorf("пустое расписание даёт задержку %s", got)
	}
}

func TestBackoffExhaustion(t *testing.T) {
	t.Parallel()

	backoff := DefaultBackoff(fixedRand{value: 0.5})
	for attempts := 0; attempts < 5; attempts++ {
		if backoff.Exhausted(attempts) {
			t.Errorf("попытки %d не исчерпаны", attempts)
		}
	}
	for _, attempts := range []int{5, 6} {
		if !backoff.Exhausted(attempts) {
			t.Errorf("попытки %d должны быть исчерпаны", attempts)
		}
	}
}

func TestBackoffNextAttemptAt(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	backoff := DefaultBackoff(fixedRand{value: 0})
	backoff.JitterRatio = 0

	next, ok := backoff.NextAttemptAt(now, 1, nil)
	if !ok || !next.Equal(now.Add(10*time.Second)) {
		t.Errorf("первый повтор = %s/%v", next, ok)
	}

	next, ok = backoff.NextAttemptAt(now, 0, nil)
	if !ok || !next.Equal(now.Add(10*time.Second)) {
		t.Errorf("нулевая попытка = %s/%v", next, ok)
	}

	next, ok = backoff.NextAttemptAt(now, 4, nil)
	if !ok || !next.Equal(now.Add(120*time.Second)) {
		t.Errorf("четвёртый повтор = %s/%v", next, ok)
	}

	if _, scheduled := backoff.NextAttemptAt(now, 5, nil); scheduled {
		t.Error("исчерпанное расписание не должно назначать повтор")
	}

	retryAfter := now.Add(10 * time.Minute)
	next, ok = backoff.NextAttemptAt(now, 1, &retryAfter)
	if !ok || !next.Equal(retryAfter) {
		t.Errorf("пауза провайдера должна иметь приоритет: %s/%v", next, ok)
	}

	pastRetryAfter := now.Add(-time.Minute)
	next, ok = backoff.NextAttemptAt(now, 1, &pastRetryAfter)
	if !ok || !next.Equal(now.Add(10*time.Second)) {
		t.Errorf("прошедшая пауза провайдера не должна применяться: %s/%v", next, ok)
	}
}

func TestNewBackoffValidation(t *testing.T) {
	t.Parallel()

	valid, err := NewBackoff([]time.Duration{time.Second}, 2, 0.1, nil)
	if err != nil || len(valid.Delays) != 1 {
		t.Fatalf("корректное расписание не создано: %v", err)
	}
	delays := []time.Duration{5 * time.Second}
	valid, err = NewBackoff(delays, 2, 0.1, nil)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	delays[0] = time.Minute
	if valid.Delays[0] != 5*time.Second {
		t.Error("NewBackoff не скопировал ряд задержек")
	}

	cases := []struct {
		name        string
		delays      []time.Duration
		maxAttempts int
		jitter      float64
	}{
		{"пустой ряд", nil, 1, 0},
		{"нулевая задержка", []time.Duration{0}, 1, 0},
		{"нулевой предел", []time.Duration{time.Second}, 0, 0},
		{"отрицательный разброс", []time.Duration{time.Second}, 1, -0.1},
		{"разброс больше единицы", []time.Duration{time.Second}, 1, 1.1},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if _, err := NewBackoff(testCase.delays, testCase.maxAttempts, testCase.jitter, nil); !errors.Is(err, ErrInvalidValue) {
				t.Errorf("ожидалась ошибка значения, получено: %v", err)
			}
		})
	}
}
