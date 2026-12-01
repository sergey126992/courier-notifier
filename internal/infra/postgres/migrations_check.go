package postgres

import (
	"context"
	"errors"

	"github.com/sergey126992/courier-notifier/internal/ports"
	"github.com/sergey126992/courier-notifier/migrations"
)

// MigrationsCheck проверяет, что схема базы соответствует встроенным миграциям.
//
// Готовность сервиса зависит от схемы: без применённых миграций трафик
// направлять нельзя, даже если соединение с базой есть.
type MigrationsCheck struct {
	queries ports.Querier
}

// NewMigrationsCheck создаёт проверку применённых миграций.
func NewMigrationsCheck(queries ports.Querier) *MigrationsCheck {
	return &MigrationsCheck{queries: queries}
}

// Name возвращает техническое имя проверки.
func (c *MigrationsCheck) Name() string {
	return "migrations"
}

// Check сравнивает последнюю применённую версию с ожидаемой.
func (c *MigrationsCheck) Check(ctx context.Context) error {
	if c.queries == nil {
		return errors.New("проверка миграций не настроена")
	}

	expected, err := migrations.MaxVersion()
	if err != nil {
		return errors.New("версия миграций не определена")
	}

	var applied int64
	row := c.queries.QueryRow(ctx, `SELECT COALESCE(max(version_id), 0) FROM goose_db_version WHERE is_applied`)
	if scanErr := row.Scan(&applied); scanErr != nil {
		return errors.New("состояние миграций не прочитано")
	}

	if applied < expected {
		return errors.New("миграции не применены")
	}

	return nil
}
