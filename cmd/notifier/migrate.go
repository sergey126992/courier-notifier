package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/observability"
)

// Режимы подкоманды migrate.
const (
	migrateUp     = "up"
	migrateDown   = "down"
	migrateStatus = "status"
)

// errProductionGuard — миграции в боевом окружении требуют явного подтверждения.
var errProductionGuard = errors.New(
	"окружение production: миграции требуют явного флага --allow-production",
)

// runMigrate применяет, откатывает и показывает состояние миграций базы.
//
// Приложение на старте базу не мигрирует: изменения структуры выполняются
// только этой командой, а боевое окружение требует явного подтверждения.
func runMigrate(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("migrate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	allowProduction := flags.Bool("allow-production", false, "разрешить миграции в боевом окружении")

	// Режим и флаги принимаются в любом порядке: migrate up --allow-production
	// и migrate --allow-production up равноценны.
	mode, rest := splitMigrateArgs(args)

	if err := flags.Parse(rest); err != nil {
		return exitUsage
	}

	switch mode {
	case migrateUp, migrateDown, migrateStatus:
	default:
		writeMigrateUsage(stderr)
		return exitUsage
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}

	if guardErr := productionGuard(cfg.Environment, *allowProduction); guardErr != nil {
		fmt.Fprintln(stderr, guardErr)
		return exitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctx, correlationID := observability.EnsureCorrelation(ctx)
	logger := newLogger(stderr, cfg)
	logger.InfoContext(ctx, "Миграции базы запускаются.",
		"status", mode,
		observability.FieldCorrelationID, correlationID)

	migrator, err := postgres.NewMigrator(ctx, cfg.DatabaseDSN)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitFailure
	}
	defer func() {
		_ = migrator.Close()
	}()

	switch mode {
	case migrateUp:
		return migrateUpCommand(ctx, migrator, stdout, stderr)
	case migrateDown:
		return migrateDownCommand(ctx, migrator, stdout, stderr)
	default:
		return migrateStatusCommand(ctx, migrator, stdout, stderr)
	}
}

// splitMigrateArgs отделяет режим от флагов: порядок не важен.
func splitMigrateArgs(args []string) (string, []string) {
	var mode string
	rest := make([]string, 0, len(args))

	for _, arg := range args {
		if mode == "" && !strings.HasPrefix(arg, "-") {
			mode = arg
			continue
		}
		rest = append(rest, arg)
	}

	return mode, rest
}

// productionGuard запрещает случайное применение миграций к боевой базе.
func productionGuard(environment config.Environment, allowProduction bool) error {
	if environment == config.EnvironmentProduction && !allowProduction {
		return errProductionGuard
	}
	return nil
}

// migrateUpCommand применяет все неприменённые миграции.
func migrateUpCommand(ctx context.Context, migrator *postgres.Migrator, stdout, stderr io.Writer) int {
	applied, err := migrator.Up(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitFailure
	}

	if len(applied) == 0 {
		fmt.Fprintln(stdout, "нет неприменённых миграций")
		return exitOK
	}

	for _, name := range applied {
		fmt.Fprintf(stdout, "применена %s\n", name)
	}

	return exitOK
}

// migrateDownCommand откатывает последнюю применённую миграцию.
func migrateDownCommand(ctx context.Context, migrator *postgres.Migrator, stdout, stderr io.Writer) int {
	name, err := migrator.Down(ctx)
	if errors.Is(err, postgres.ErrNoAppliedMigration) {
		fmt.Fprintln(stdout, "нет применённых миграций")
		return exitOK
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitFailure
	}

	fmt.Fprintf(stdout, "откачена %s\n", name)

	return exitOK
}

// migrateStatusCommand печатает состояние миграций построчно.
func migrateStatusCommand(ctx context.Context, migrator *postgres.Migrator, stdout, stderr io.Writer) int {
	states, err := migrator.Status(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitFailure
	}

	fmt.Fprintf(stdout, "%-8s %-9s %-21s %s\n", "version", "state", "applied_at", "name")
	for _, state := range states {
		appliedAt := "-"
		if !state.AppliedAt.IsZero() {
			appliedAt = state.AppliedAt.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(stdout, "%-8d %-9s %-21s %s\n", state.Version, state.State, appliedAt, state.Name)
	}

	return exitOK
}

// writeMigrateUsage печатает справку по режимам миграций.
func writeMigrateUsage(w io.Writer) {
	fmt.Fprint(w, strings.TrimSpace(`
Использование:
  notifier migrate <режим> [--allow-production]

Режимы:
  up      применить все неприменённые миграции
  down    откатить последнюю применённую миграцию
  status  показать состояние миграций

Боевое окружение требует явного флага --allow-production.
`)+"\n")
}
