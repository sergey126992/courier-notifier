package integration_test

import (
	"errors"
	"os"
	"testing"

	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
)

// TestMigrationsAreReversible запускается последним: откатывает все миграции
// и применяет их заново. Тест доказывает наличие парного Down у каждой.
func TestMigrationsAreReversible(t *testing.T) {
	pool := requirePool(t)
	dsn := os.Getenv("NOTIFIER_TEST_DATABASE_DSN")
	if dsn == "" {
		t.Skip("нет NOTIFIER_TEST_DATABASE_DSN")
	}

	ctx := testContext(t)
	migrator, err := postgres.NewMigrator(ctx, dsn)
	if err != nil {
		t.Fatalf("мигратор: %v", err)
	}
	defer func() {
		_ = migrator.Close()
	}()

	rolledBack := 0
	for {
		_, downErr := migrator.Down(ctx)
		if errors.Is(downErr, postgres.ErrNoAppliedMigration) {
			break
		}
		if downErr != nil {
			t.Fatalf("откат миграции: %v", downErr)
		}
		rolledBack++
	}
	if rolledBack < 13 {
		t.Fatalf("откачено миграций = %d, ожидалось не меньше 13", rolledBack)
	}

	var exists string
	if opErr := pool.QueryRow(ctx, `SELECT COALESCE(to_regclass('public.notifications')::text, '')`).Scan(&exists); opErr != nil {
		t.Fatalf("проверка отсутствия таблицы: %v", opErr)
	}
	if exists != "" {
		t.Fatalf("после отката таблица notifications осталась: %s", exists)
	}

	applied, err := migrator.Up(ctx)
	if err != nil || len(applied) < 13 {
		t.Fatalf("повторное применение миграций: %d, %v", len(applied), err)
	}

	if err := pool.QueryRow(ctx, `SELECT COALESCE(to_regclass('public.notifications')::text, '')`).Scan(&exists); err != nil {
		t.Fatalf("проверка таблицы после повторного применения: %v", err)
	}
	if exists == "" {
		t.Fatal("после повторного применения таблица notifications не создана")
	}
}
