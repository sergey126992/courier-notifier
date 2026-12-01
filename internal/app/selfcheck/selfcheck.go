// Package selfcheck — сценарий самопроверки сервиса перед запуском.
//
// Шаги выполняются по порядку и только техническими формулировками:
// конфигурация, читаемость каталога схем, доступность базы, объявление
// топологии брокера. Значения секретов и строки подключения в вывод не
// попадают. По итогу выбирается код завершения: 0 — проверка пройдена,
// 2 — некорректная конфигурация, 3 — недоступная зависимость.
package selfcheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Коды завершения самопроверки.
const (
	// CodeOK — проверка пройдена.
	CodeOK = 0
	// CodeInvalid — конфигурация некорректна.
	CodeInvalid = 2
	// CodeUnavailable — зависимость недоступна.
	CodeUnavailable = 3
)

// stepConfig — имя шага проверки конфигурации.
const stepConfig = "config"

// stepTopology — имя шага объявления топологии брокера.
const stepTopology = "topology"

// defaultTimeout ограничивает один шаг, если настройка не задана.
const defaultTimeout = 5 * time.Second

// Состояния шага.
const (
	statusOK    = "ok"
	statusError = "error"
)

// Dependency — проверяемая зависимость.
type Dependency interface {
	// Name возвращает техническое имя шага.
	Name() string
	// Check возвращает ошибку, если зависимость недоступна.
	Check(ctx context.Context) error
}

// Step — результат одного шага самопроверки.
type Step struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// Result — итог самопроверки.
type Result struct {
	Steps []Step `json:"steps"`
}

// OK сообщает, что все шаги пройдены.
func (r Result) OK() bool {
	for _, step := range r.Steps {
		if step.Status != statusOK {
			return false
		}
	}
	return true
}

// ExitCode выбирает код завершения по итогу шагов.
//
// Некорректная конфигурация важнее недоступной зависимости: исправлять
// настройки нужно до проверки окружения.
func (r Result) ExitCode() int {
	code := CodeOK

	for _, step := range r.Steps {
		if step.Status == statusOK {
			continue
		}
		if step.Name == stepConfig {
			return CodeInvalid
		}
		code = CodeUnavailable
	}

	return code
}

// Options — состав самопроверки.
type Options struct {
	// Dependencies — шаги в порядке вывода.
	Dependencies []Dependency
	// Topology — объявление топологии брокера; nil пропускает шаг.
	Topology ports.BrokerTopology
	// TopologySpec — описание топологии для объявления. Пустое описание
	// проверяет только право сервиса открыть канал.
	TopologySpec ports.Topology
	// Timeout ограничивает один шаг.
	Timeout time.Duration
}

// Run выполняет шаги по порядку. Отказ одного шага не мешает остальным:
// вывод должен показать все проблемы окружения сразу.
func Run(ctx context.Context, opts Options) Result {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}

	result := Result{Steps: make([]Step, 0, len(opts.Dependencies)+1)}

	for _, dependency := range opts.Dependencies {
		result.Steps = append(result.Steps, runStep(ctx, timeout, dependency.Name(), dependency.Check))
	}

	if opts.Topology != nil {
		declare := func(ctx context.Context) error {
			// Самопроверка объявляет реальную топологию: расхождение
			// аргументов видно до запуска процесса.
			return opts.Topology.Declare(ctx, opts.TopologySpec)
		}
		result.Steps = append(result.Steps, runStep(ctx, timeout, stepTopology, declare))
	}

	return result
}

// runStep выполняет шаг с таймаутом и переводит ошибку в результат.
func runStep(ctx context.Context, timeout time.Duration, name string, check func(context.Context) error) Step {
	stepCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	err := check(stepCtx)

	step := Step{Name: name, Status: statusOK}
	if err != nil {
		step.Status = statusError
		step.Detail = detail(err)
	}

	return step
}

// detail возвращает текст причины без значений секретов.
func detail(err error) string {
	text := err.Error()
	if errors.Is(err, context.DeadlineExceeded) {
		text = "проверка не уложилась в отведённое время"
	}

	const limit = 512
	if len(text) > limit {
		text = text[:limit] + "…"
	}

	return text
}

// machineView — машинно-читаемый вывод для CI.
type machineView struct {
	Status   string `json:"status"`
	ExitCode int    `json:"exit_code"`
	Steps    []Step `json:"steps"`
}

// WriteJSON печатает итог в машинно-читаемом виде.
func WriteJSON(w io.Writer, result Result) error {
	status := statusOK
	if !result.OK() {
		status = statusError
	}

	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")

	return encoder.Encode(machineView{
		Status:   status,
		ExitCode: result.ExitCode(),
		Steps:    result.Steps,
	})
}

// WriteText печатает итог построчно.
func WriteText(w io.Writer, result Result) error {
	const indent = "                   "

	for _, step := range result.Steps {
		line := fmt.Sprintf("%-11s %s", step.Name, step.Status)
		if step.Detail != "" {
			line += " " + strings.ReplaceAll(step.Detail, "\n", "\n"+indent)
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}

	if result.OK() {
		_, err := fmt.Fprintf(w, "Итог: проверка пройдена (код %d)\n", CodeOK)
		return err
	}

	_, err := fmt.Fprintf(w, "Итог: проверка не пройдена (код %d)\n", result.ExitCode())
	return err
}
