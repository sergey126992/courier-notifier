package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/sergey126992/courier-notifier/internal/config"
)

func TestRunHelp(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := run([]string{"--help"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("код = %d", code)
	}

	for _, want := range []string{"serve", "consume", "check", "migrate", "version", "Коды возврата"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("в справке нет %q", want)
		}
	}
	if stderr.Len() != 0 {
		t.Errorf("справка должна идти в stdout, а не в stderr: %s", stderr.String())
	}
}

func TestRunWithoutArguments(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := run(nil, &stdout, &stderr); code != exitUsage {
		t.Fatalf("код = %d, ожидался %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "notifier") {
		t.Errorf("ожидалась справка в stderr: %s", stderr.String())
	}
}

func TestRunUnknownSubcommand(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := run([]string{"explode"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("код = %d, ожидался %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "неизвестная подкоманда") {
		t.Errorf("ожидалось сообщение о неизвестной подкоманде: %s", stderr.String())
	}
	if strings.Contains(stderr.String(), "explode") {
		t.Errorf("непроверенный аргумент не должен попадать в вывод: %s", stderr.String())
	}
}

func TestRunVersion(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := run([]string{"version"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("код = %d", code)
	}
	if !strings.HasPrefix(stdout.String(), "notifier ") {
		t.Errorf("вывод версии = %q", stdout.String())
	}
	if !strings.Contains(stdout.String(), buildVersion) {
		t.Errorf("в выводе нет версии сборки: %s", stdout.String())
	}
}

func TestDLQUsage(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := run([]string{"dlq"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("код = %d, ожидался %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "redrive") {
		t.Errorf("ожидалась подсказка redrive: %s", stderr.String())
	}

	var unknownOut, unknownErr bytes.Buffer
	if code := run([]string{"dlq", "explode"}, &unknownOut, &unknownErr); code != exitUsage {
		t.Fatalf("код = %d, ожидался %d", code, exitUsage)
	}
	if !strings.Contains(unknownErr.String(), "redrive") {
		t.Errorf("ожидалась подсказка redrive: %s", unknownErr.String())
	}
}

func TestAllDeclaredSubcommandsRegistered(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"serve", "consume", "send", "outbox", "purge", "dlq", "telegram", "check", "migrate", "version", "help"} {
		if _, ok := subcommands[name]; !ok {
			t.Errorf("подкоманда %q не зарегистрирована", name)
		}
	}
}

func TestTelegramUsage(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := run([]string{"telegram"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("код = %d, ожидался %d", code, exitUsage)
	}

	var unknownOut, unknownErr bytes.Buffer
	if code := run([]string{"telegram", "explode"}, &unknownOut, &unknownErr); code != exitUsage {
		t.Fatalf("код = %d, ожидался %d", code, exitUsage)
	}
}

func TestMigrateUsageWithoutMode(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := run([]string{"migrate"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("код = %d, ожидался %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "notifier migrate") {
		t.Errorf("ожидалась справка по режимам: %s", stderr.String())
	}
}

func TestMigrateRejectsUnknownMode(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := run([]string{"migrate", "sideways"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("код = %d, ожидался %d", code, exitUsage)
	}
}

func TestSplitMigrateArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		args     []string
		wantMode string
		wantRest []string
	}{
		{name: "режим первым", args: []string{"up"}, wantMode: "up"},
		{name: "флаг после режима", args: []string{"status", "--allow-production"}, wantMode: "status", wantRest: []string{"--allow-production"}},
		{name: "флаг перед режимом", args: []string{"--allow-production", "down"}, wantMode: "down", wantRest: []string{"--allow-production"}},
		{name: "без аргументов", args: nil, wantMode: ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			mode, rest := splitMigrateArgs(test.args)
			if mode != test.wantMode {
				t.Errorf("режим = %q, ожидался %q", mode, test.wantMode)
			}
			if strings.Join(rest, " ") != strings.Join(test.wantRest, " ") {
				t.Errorf("аргументы = %v, ожидались %v", rest, test.wantRest)
			}
		})
	}
}

func TestProductionGuard(t *testing.T) {
	t.Parallel()

	if err := productionGuard(config.EnvironmentProduction, false); err == nil {
		t.Error("боевое окружение без явного флага должно останавливать миграции")
	}
	if err := productionGuard(config.EnvironmentProduction, true); err != nil {
		t.Errorf("явный флаг должен разрешать миграции: %v", err)
	}
	if err := productionGuard(config.EnvironmentDevelopment, false); err != nil {
		t.Errorf("в разработке флаг не нужен: %v", err)
	}
}

func TestCheckFailsWithoutConfiguration(t *testing.T) {
	// Проверка без переменных окружения не должна обращаться к зависимостям
	// и обязана вернуть код некорректной конфигурации.
	t.Setenv("NOTIFIER_ENV", "")
	t.Setenv("NOTIFIER_HTTP_PORT", "")
	t.Setenv("NOTIFIER_DB_DSN", "")
	t.Setenv("NOTIFIER_RABBITMQ_URL", "")
	t.Setenv("NOTIFIER_CONTRACTS_DIR", "")

	var stdout, stderr bytes.Buffer
	if code := run([]string{"check"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("код = %d, ожидался %d", code, exitUsage)
	}
	if !strings.Contains(stdout.String(), "config") {
		t.Errorf("ожидался шаг config в выводе: %s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "NOTIFIER_DB_DSN") {
		t.Errorf("ожидалось имя переменной в выводе: %s", stdout.String())
	}
}
