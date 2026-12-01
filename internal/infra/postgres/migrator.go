package postgres

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // драйвер database/sql нужен goose
	"github.com/pressly/goose/v3"

	"github.com/sergey126992/courier-notifier/migrations"
)

// ErrNoAppliedMigration — откатывать нечего.
var ErrNoAppliedMigration = errors.New("нет применённых миграций")

// Ошибки механизма миграций: тексты без строки подключения и её частей.
var (
	// ErrDatabaseUnavailable — база не отвечает.
	ErrDatabaseUnavailable = errors.New("база недоступна")
	// ErrMigrationFailed — миграция не применилась.
	ErrMigrationFailed = errors.New("не удалось применить миграции")
	// ErrRollbackFailed — откат не выполнен.
	ErrRollbackFailed = errors.New("не удалось откатить миграцию")
	// ErrStatusFailed — состояние миграций не прочитано.
	ErrStatusFailed = errors.New("не удалось прочитать состояние миграций")
)

// MigrationState — состояние одной миграции.
type MigrationState struct {
	Version   int64
	Name      string
	State     string
	AppliedAt time.Time
}

// Migrator применяет и откатывает миграции базы сервиса.
type Migrator struct {
	provider *goose.Provider
}

// NewMigrator открывает соединение с базой и готовит механизм миграций.
func NewMigrator(ctx context.Context, dsn string) (*Migrator, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, errors.New("не удалось открыть соединение с базой")
	}
	// Миграции применяются строго последовательно: один исполнитель.
	db.SetMaxOpenConns(1)

	if pingErr := db.PingContext(ctx); pingErr != nil {
		_ = db.Close()
		return nil, ErrDatabaseUnavailable
	}

	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	if err != nil {
		_ = db.Close()
		return nil, errors.New("не удалось подготовить миграции")
	}

	return &Migrator{provider: provider}, nil
}

// Close закрывает соединение с базой.
func (m *Migrator) Close() error {
	return m.provider.Close()
}

// Up применяет все неприменённые миграции и возвращает их имена.
func (m *Migrator) Up(ctx context.Context) ([]string, error) {
	results, err := m.provider.Up(ctx)
	if err != nil {
		return nil, ErrMigrationFailed
	}

	applied := make([]string, 0, len(results))
	for _, result := range results {
		applied = append(applied, migrationName(result.Source.Path))
	}

	return applied, nil
}

// Down откатывает последнюю применённую миграцию.
func (m *Migrator) Down(ctx context.Context) (string, error) {
	result, err := m.provider.Down(ctx)
	if err != nil {
		if errors.Is(err, goose.ErrNoNextVersion) {
			return "", ErrNoAppliedMigration
		}
		return "", ErrRollbackFailed
	}

	return migrationName(result.Source.Path), nil
}

// Status возвращает состояние всех миграций в порядке номеров.
func (m *Migrator) Status(ctx context.Context) ([]MigrationState, error) {
	statuses, err := m.provider.Status(ctx)
	if err != nil {
		return nil, ErrStatusFailed
	}

	states := make([]MigrationState, 0, len(statuses))
	for _, status := range statuses {
		states = append(states, MigrationState{
			Version:   status.Source.Version,
			Name:      migrationName(status.Source.Path),
			State:     string(status.State),
			AppliedAt: status.AppliedAt,
		})
	}

	return states, nil
}

// migrationName выделяет имя файла миграции из пути источника.
func migrationName(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Base(path)
}
