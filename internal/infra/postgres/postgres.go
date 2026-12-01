// Package postgres содержит проверку доступности базы сервиса.
package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Check — короткая проверка доступности PostgreSQL.
type Check struct {
	dsn string
}

// NewCheck создаёт проверку для указанной строки подключения.
func NewCheck(dsn string) *Check {
	return &Check{dsn: dsn}
}

// Name возвращает техническое имя проверки.
func (c *Check) Name() string {
	return "database"
}

// Check открывает одно соединение и выполняет короткий запрос.
//
// Ошибка возвращается без строки подключения и её частей: сведения о хосте,
// роли и секрете остаются только в конфигурации.
func (c *Check) Check(ctx context.Context) error {
	conn, err := pgx.Connect(ctx, c.dsn)
	if err != nil {
		return errors.New("не удалось подключиться к базе")
	}
	defer func() {
		_ = conn.Close(context.WithoutCancel(ctx))
	}()

	var result int
	if err := conn.QueryRow(ctx, "select 1").Scan(&result); err != nil {
		return errors.New("запрос проверки базы не выполнен")
	}

	return nil
}
