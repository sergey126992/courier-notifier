package postgres_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
)

func TestName(t *testing.T) {
	t.Parallel()

	if got := postgres.NewCheck("postgres://localhost/db").Name(); got != "database" {
		t.Errorf("имя проверки = %q", got)
	}
}

func TestCheckHidesConnectionString(t *testing.T) {
	t.Parallel()

	// Порт 1 закрыт: соединение отклоняется сразу, сетевого ожидания нет.
	check := postgres.NewCheck("postgres://notifier:supersecret@127.0.0.1:1/notifier?sslmode=disable")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	err := check.Check(ctx)
	if err == nil {
		t.Fatal("ожидалась ошибка соединения")
	}
	if strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("секрет попал в текст ошибки: %v", err)
	}
}

// TestCheckAgainstRunningDatabase проверяет настоящее соединение только при
// поднятой базе: без неё тест пропускается и не висит.
func TestCheckAgainstRunningDatabase(t *testing.T) {
	if testing.Short() {
		t.Skip("в коротком режиме внешние зависимости не проверяются")
	}

	dsn := os.Getenv("NOTIFIER_TEST_DATABASE_DSN")
	if dsn == "" {
		t.Skip("нет NOTIFIER_TEST_DATABASE_DSN: база для проверки не поднята")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := postgres.NewCheck(dsn).Check(ctx); err != nil {
		t.Fatalf("проверка базы не прошла: %v", err)
	}
}
