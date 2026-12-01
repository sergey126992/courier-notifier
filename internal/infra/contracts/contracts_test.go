package contracts_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/sergey126992/courier-notifier/internal/infra/contracts"
)

func TestName(t *testing.T) {
	t.Parallel()

	if got := contracts.NewCheck("schemas").Name(); got != "contracts" {
		t.Errorf("имя проверки = %q", got)
	}
}

func TestCheckRequiresSchemaFiles(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	check := contracts.NewCheck(directory)

	if err := check.Check(context.Background()); err == nil {
		t.Fatal("пустой каталог должен считаться ошибкой")
	}

	if err := os.WriteFile(filepath.Join(directory, "order-created.v1.json"), []byte("{}"), 0o600); err != nil {
		t.Fatalf("не удалось создать схему: %v", err)
	}

	if err := check.Check(context.Background()); err != nil {
		t.Fatalf("читаемый каталог со схемой: %v", err)
	}
}

func TestCheckMissingDirectory(t *testing.T) {
	t.Parallel()

	check := contracts.NewCheck(filepath.Join(t.TempDir(), "absent"))

	err := check.Check(context.Background())
	if err == nil {
		t.Fatal("отсутствующий каталог должен считаться ошибкой")
	}
}

func TestCheckRespectsCancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := contracts.NewCheck(t.TempDir()).Check(ctx); err == nil {
		t.Fatal("ожидалась ошибка отменённого контекста")
	}
}
