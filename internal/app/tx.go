package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sergey126992/courier-notifier/internal/ports"
)

const rollbackTimeout = 5 * time.Second

// WithinTransaction выполняет функцию в одной транзакции.
//
// Граница транзакции видна только здесь: репозитории получают Tx параметром.
// При ошибке функции, панике или отмене контекста выполняется откат;
// сетевые вызовы внутри транзакции запрещены правилом слоя.
func WithinTransaction(
	ctx context.Context,
	beginner ports.TxBeginner,
	fn func(ctx context.Context, tx ports.Tx) error,
) (err error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}

	tx, err := beginner.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("открытие транзакции: %w", err)
	}

	completed := false
	defer func() {
		if completed {
			return
		}
		if panicValue := recover(); panicValue != nil {
			_ = rollback(ctx, tx)
			panic(panicValue)
		}
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			err = errors.Join(err, rollbackErr)
		}
	}()

	if fnErr := fn(ctx, tx); fnErr != nil {
		return fnErr
	}
	if commitErr := tx.Commit(ctx); commitErr != nil {
		return fmt.Errorf("фиксация транзакции: %w", commitErr)
	}
	completed = true
	return nil
}

func rollback(ctx context.Context, tx ports.Tx) error {
	rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
	defer cancel()

	if err := tx.Rollback(rollbackCtx); err != nil {
		return fmt.Errorf("откат транзакции: %w", err)
	}
	return nil
}
