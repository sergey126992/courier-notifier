package selfcheck_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/sergey126992/courier-notifier/internal/app/selfcheck"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// fakeDependency — подставной шаг самопроверки.
type fakeDependency struct {
	name string
	err  error
}

func (f fakeDependency) Name() string { return f.name }

func (f fakeDependency) Check(context.Context) error { return f.err }

// fakeTopology — подставное объявление топологии.
type fakeTopology struct{ err error }

func (f fakeTopology) Declare(context.Context, ports.Topology) error { return f.err }

func TestRunAllStepsOK(t *testing.T) {
	t.Parallel()

	result := selfcheck.Run(context.Background(), selfcheck.Options{
		Dependencies: []selfcheck.Dependency{
			fakeDependency{name: "config"},
			fakeDependency{name: "contracts"},
			fakeDependency{name: "database"},
		},
		Topology: fakeTopology{},
	})

	if !result.OK() {
		t.Fatalf("ожидался успех: %+v", result.Steps)
	}
	if code := result.ExitCode(); code != selfcheck.CodeOK {
		t.Errorf("код = %d", code)
	}
	if len(result.Steps) != 4 {
		t.Fatalf("шагов = %d, ожидалось 4", len(result.Steps))
	}
	if result.Steps[3].Name != "topology" {
		t.Errorf("последний шаг = %q", result.Steps[3].Name)
	}
}

func TestRunExitCodes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		deps     []selfcheck.Dependency
		topology ports.BrokerTopology
		wantCode int
	}{
		{
			name:     "некорректная конфигурация",
			deps:     []selfcheck.Dependency{fakeDependency{name: "config", err: errors.New("NOTIFIER_ENV: не задана")}},
			wantCode: selfcheck.CodeInvalid,
		},
		{
			name:     "недоступная база",
			deps:     []selfcheck.Dependency{fakeDependency{name: "config"}, fakeDependency{name: "database", err: errors.New("нет соединения")}},
			wantCode: selfcheck.CodeUnavailable,
		},
		{
			name:     "недоступный брокер при объявлении топологии",
			deps:     []selfcheck.Dependency{fakeDependency{name: "config"}},
			topology: fakeTopology{err: errors.New("нет канала")},
			wantCode: selfcheck.CodeUnavailable,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			opts := selfcheck.Options{Dependencies: test.deps, Topology: test.topology}
			result := selfcheck.Run(context.Background(), opts)

			if code := result.ExitCode(); code != test.wantCode {
				t.Fatalf("код = %d, ожидался %d", code, test.wantCode)
			}
			if result.OK() {
				t.Error("итог не должен быть успешным")
			}
		})
	}
}

func TestWriteText(t *testing.T) {
	t.Parallel()

	result := selfcheck.Run(context.Background(), selfcheck.Options{
		Dependencies: []selfcheck.Dependency{
			fakeDependency{name: "config"},
			fakeDependency{name: "database", err: errors.New("не удалось подключиться к базе")},
		},
	})

	var buffer bytes.Buffer
	if err := selfcheck.WriteText(&buffer, result); err != nil {
		t.Fatalf("вывод не сформирован: %v", err)
	}

	output := buffer.String()
	for _, want := range []string{"config      ok", "database    error", "не удалось подключиться к базе", "код 3"} {
		if !strings.Contains(output, want) {
			t.Errorf("в выводе нет %q:\n%s", want, output)
		}
	}
}

func TestWriteJSON(t *testing.T) {
	t.Parallel()

	result := selfcheck.Run(context.Background(), selfcheck.Options{
		Dependencies: []selfcheck.Dependency{fakeDependency{name: "config"}},
	})

	var buffer bytes.Buffer
	if err := selfcheck.WriteJSON(&buffer, result); err != nil {
		t.Fatalf("JSON не сформирован: %v", err)
	}

	var payload struct {
		Status   string `json:"status"`
		ExitCode int    `json:"exit_code"`
		Steps    []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(buffer.Bytes(), &payload); err != nil {
		t.Fatalf("вывод не является JSON: %v", err)
	}
	if payload.Status != "ok" || payload.ExitCode != 0 {
		t.Errorf("итог = %+v", payload)
	}
	if len(payload.Steps) != 1 || payload.Steps[0].Name != "config" {
		t.Errorf("шаги = %+v", payload.Steps)
	}
}
