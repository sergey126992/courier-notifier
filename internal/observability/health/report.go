package health

import (
	"context"
	"errors"
	"time"
)

// Status — состояние сервиса целиком.
type Status string

// Значения состояния сервиса.
const (
	// StatusOK — все зависимости доступны и пороги не превышены.
	StatusOK Status = "ok"
	// StatusDegraded — сбой зависимости или превышение порога.
	StatusDegraded Status = "degraded"
)

// Состояния отдельной проверки.
const (
	// CheckOK — проверка пройдена.
	CheckOK = "ok"
	// CheckError — проверка не пройдена.
	CheckError = "error"
)

// Коды причин отказа проверки: короткие и без подробностей.
const (
	// ReasonTimeout — проверка не уложилась в таймаут.
	ReasonTimeout = "timeout"
	// ReasonThreshold — превышен порог.
	ReasonThreshold = "threshold"
	// ReasonUnavailable — зависимость недоступна.
	ReasonUnavailable = "unavailable"
)

// CheckResult — состояние одной проверки.
type CheckResult struct {
	Name   string
	Status string
	Reason string
}

// Report — снимок состояния сервиса.
type Report struct {
	Status      Status
	Checks      []CheckResult
	GeneratedAt time.Time
	// Mode — активный режим сервиса: только флаги, без подробностей.
	Mode Mode
	// Version — версия сборки сервиса.
	Version string
}

// Mode — активный режим сервиса на время перехода.
//
// Флаги видны оператору в состоянии: активный режим определяется по ответу
// сервиса, а не по памяти оператора.
type Mode struct {
	// SenderEnabled — сервис вызывает каналы доставки.
	SenderEnabled bool
	// PublishReverseEvents — сервис пишет и публикует обратные события.
	PublishReverseEvents bool
}

// Healthy сообщает, что сервис в норме.
func (r Report) Healthy() bool {
	return r.Status == StatusOK
}

// Body — тело ответа служебного адреса.
type Body struct {
	Status      string            `json:"status"`
	Checks      map[string]string `json:"checks"`
	GeneratedAt time.Time         `json:"generated_at"`
	// Mode — флаги активного режима без подробностей.
	Mode BodyMode `json:"mode"`
	// Version — версия сборки сервиса.
	Version string `json:"version"`
}

// BodyMode — флаги активного режима в ответе состояния.
type BodyMode struct {
	// SenderEnabled — отправка включена.
	SenderEnabled bool `json:"sender_enabled"`
	// PublishReverseEvents — публикация обратных событий включена.
	PublishReverseEvents bool `json:"publish_reverse_events"`
}

// Body переводит снимок в тело ответа: только статусы проверок, без подробностей.
func (r Report) Body() Body {
	checks := make(map[string]string, len(r.Checks))
	for _, check := range r.Checks {
		checks[check.Name] = check.Status
	}

	return Body{
		Status:      string(r.Status),
		Checks:      checks,
		GeneratedAt: r.GeneratedAt,
		Mode: BodyMode{
			SenderEnabled:        r.Mode.SenderEnabled,
			PublishReverseEvents: r.Mode.PublishReverseEvents,
		},
		Version: r.Version,
	}
}

// clone возвращает копию снимка, чтобы кеш нельзя было изменить извне.
func (r Report) clone() Report {
	checks := make([]CheckResult, len(r.Checks))
	copy(checks, r.Checks)

	return Report{
		Status:      r.Status,
		Checks:      checks,
		GeneratedAt: r.GeneratedAt,
		Mode:        r.Mode,
		Version:     r.Version,
	}
}

// statusFor переводит ошибку проверки в состояние.
func statusFor(err error) string {
	if err == nil {
		return CheckOK
	}
	return CheckError
}

// reasonFor переводит ошибку проверки в короткий код причины.
func reasonFor(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errThreshold):
		return ReasonThreshold
	case isTimeout(err):
		return ReasonTimeout
	default:
		return ReasonUnavailable
	}
}

// isTimeout сообщает, что ошибка вызвана истечением таймаута.
func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}

	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) {
		return timeout.Timeout()
	}

	return false
}
