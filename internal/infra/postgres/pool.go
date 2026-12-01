package postgres

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// Pool — пул соединений PostgreSQL.
//
// Пул создаётся один раз при сборке процесса и передаётся в репозитории;
// сценарии пул не создают.
type Pool struct {
	pool *pgxpool.Pool
}

var (
	_ ports.Querier    = (*Pool)(nil)
	_ ports.TxBeginner = (*Pool)(nil)
)

// NewPool открывает пул с ограничениями и таймаутами из конфигурации.
//
// При недоступной базе выполняется ограниченное число попыток с паузой;
// отмена контекста прерывает ожидание. Текст ошибки не содержит строку
// подключения и её части.
func NewPool(ctx context.Context, dsn string, cfg config.DatabaseConfig) (*Pool, error) {
	poolConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("некорректная строка подключения к базе")
	}

	poolConfig.MaxConns = cfg.MaxConns
	poolConfig.MinConns = cfg.MinConns
	poolConfig.MaxConnLifetime = cfg.MaxConnLifetime
	poolConfig.MaxConnIdleTime = cfg.MaxConnIdleTime
	poolConfig.HealthCheckPeriod = time.Minute
	poolConfig.ConnConfig.ConnectTimeout = cfg.ConnectTimeout
	poolConfig.ConnConfig.RuntimeParams["application_name"] = "courier-notifier"
	poolConfig.ConnConfig.RuntimeParams["statement_timeout"] = strconv.FormatInt(cfg.QueryTimeout.Milliseconds(), 10)

	attempts := cfg.ConnectAttempts
	if attempts < 1 {
		attempts = 1
	}

	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		pool, openErr := pgxpool.NewWithConfig(ctx, poolConfig)
		if openErr == nil {
			pingCtx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
			pingErr := pool.Ping(pingCtx)
			cancel()
			if pingErr == nil {
				return &Pool{pool: pool}, nil
			}
			pool.Close()
			lastErr = pingErr
		} else {
			lastErr = openErr
		}

		if attempt+1 == attempts {
			break
		}

		timer := time.NewTimer(cfg.RetryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, errors.New("подключение к базе отменено")
		case <-timer.C:
		}
	}

	_ = lastErr
	return nil, errors.New("не удалось подключиться к базе")
}

// Close закрывает пул.
func (p *Pool) Close() { p.pool.Close() }

// Ping проверяет соединение с базой.
func (p *Pool) Ping(ctx context.Context) error {
	if err := p.pool.Ping(ctx); err != nil {
		return errors.New("база данных недоступна")
	}
	return nil
}

// Exec выполняет команду без результата.
func (p *Pool) Exec(ctx context.Context, query string, args ...any) (ports.Result, error) {
	return p.pool.Exec(ctx, query, args...)
}

// Query выполняет запрос со строками.
func (p *Pool) Query(ctx context.Context, query string, args ...any) (ports.Rows, error) {
	return p.pool.Query(ctx, query, args...)
}

// QueryRow выполняет запрос с одной строкой.
func (p *Pool) QueryRow(ctx context.Context, query string, args ...any) ports.Row {
	return p.pool.QueryRow(ctx, query, args...)
}

// BeginTx открывает транзакцию.
func (p *Pool) BeginTx(ctx context.Context) (ports.Tx, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, errors.New("не удалось начать транзакцию")
	}
	return &txAdapter{tx: tx}, nil
}

// Stat возвращает снимок состояния пула.
func (p *Pool) Stat() *pgxpool.Stat { return p.pool.Stat() }

// txAdapter приводит pgx.Tx к порту ports.Tx.
type txAdapter struct {
	tx pgx.Tx
}

var _ ports.Tx = (*txAdapter)(nil)

func (t *txAdapter) Exec(ctx context.Context, query string, args ...any) (ports.Result, error) {
	return t.tx.Exec(ctx, query, args...)
}

func (t *txAdapter) Query(ctx context.Context, query string, args ...any) (ports.Rows, error) {
	return t.tx.Query(ctx, query, args...)
}

func (t *txAdapter) QueryRow(ctx context.Context, query string, args ...any) ports.Row {
	return t.tx.QueryRow(ctx, query, args...)
}

func (t *txAdapter) Commit(ctx context.Context) error {
	return t.tx.Commit(ctx)
}

func (t *txAdapter) Rollback(ctx context.Context) error {
	return t.tx.Rollback(ctx)
}
