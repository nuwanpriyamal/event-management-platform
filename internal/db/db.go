// Package db opens the database, runs migrations and provides transaction
// helpers that carry the acting user into the audit trigger.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync/atomic"
	"time"

	"github.com/doug-martin/goqu/v9"
	_ "github.com/doug-martin/goqu/v9/dialect/postgres"
	"github.com/golang-migrate/migrate/v4"
	migratepgx "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"

	"github.com/nuwanpriyamal/event-management-platform/migrations"
)

// Dialect builds parameterised Postgres SQL.
var Dialect = goqu.Dialect("postgres")

// Open connects with pgx under database/sql and wraps it with sqlx.
// Every query passes through queryTracer so tests can count round trips.
func Open(ctx context.Context, url string) (*sqlx.DB, error) {
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.Tracer = queryTracer{}
	sqldb := stdlib.OpenDB(*cfg)
	sqldb.SetMaxOpenConns(40)
	sqldb.SetMaxIdleConns(10)
	if err := sqldb.PingContext(ctx); err != nil {
		_ = sqldb.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return sqlx.NewDb(sqldb, "pgx"), nil
}

// Migrate applies all pending up migrations.
func Migrate(db *sqlx.DB) error {
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return err
	}
	drv, err := migratepgx.WithInstance(db.DB, &migratepgx.Config{})
	if err != nil {
		return err
	}
	m, err := migrate.NewWithInstance("iofs", src, "pgx5", drv)
	if err != nil {
		return err
	}
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Query counting
// ---------------------------------------------------------------------------

type counterKey struct{}

// QueryCounter counts statements executed under a context.
type QueryCounter struct{ n atomic.Int64 }

// Count returns the number of statements seen so far.
func (c *QueryCounter) Count() int64 { return c.n.Load() }

// WithQueryCounter returns a context whose queries are counted by c.
func WithQueryCounter(ctx context.Context, c *QueryCounter) context.Context {
	return context.WithValue(ctx, counterKey{}, c)
}

type queryTracer struct{}

func (queryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if c, ok := ctx.Value(counterKey{}).(*QueryCounter); ok {
		c.n.Add(1)
	}
	return ctx
}

func (queryTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// ---------------------------------------------------------------------------
// Transactions
// ---------------------------------------------------------------------------

// InTx runs fn in a transaction. actorID (may be empty for system writes) is
// exposed to the audit trigger as the transaction-local app.actor_id.
//
// When Postgres aborts the transaction as a deadlock victim (40P01) or a
// serialization failure (40001), the whole transaction is run again, up to
// maxAttempts times. These are not errors of the request: Postgres picks a
// victim to break a cycle of waits, e.g. concurrent inserts of overlapping
// speaker bookings waiting on each other. On the retry the winner has
// committed, so the loser gets the real answer (a 409 conflict), not a 500.
// fn must therefore have no effects outside the transaction.
func InTx(ctx context.Context, db *sqlx.DB, actorID string, fn func(tx *sqlx.Tx) error) error {
	const maxAttempts = 4
	for attempt := 1; ; attempt++ {
		err := inTxOnce(ctx, db, actorID, fn)
		if err == nil || attempt == maxAttempts || !IsRetryable(err) {
			return err
		}
		// Short randomised pause so the retried transactions don't collide again in lockstep.
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt*5+rand.IntN(10)) * time.Millisecond):
		}
	}
}

// IsRetryable reports a deadlock or serialization failure: the transaction
// did nothing wrong and may simply be run again.
func IsRetryable(err error) bool {
	pe, ok := PgError(err)
	return ok && (pe.Code == "40P01" || pe.Code == "40001")
}

func inTxOnce(ctx context.Context, db *sqlx.DB, actorID string, fn func(tx *sqlx.Tx) error) (err error) {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if _, err = tx.ExecContext(ctx, `SELECT set_config('app.actor_id', $1, true)`, actorID); err != nil {
		return err
	}
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ---------------------------------------------------------------------------
// Error classification
// ---------------------------------------------------------------------------

// PgError returns the Postgres error inside err, if any.
func PgError(err error) (*pgconn.PgError, bool) {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe, true
	}
	return nil, false
}

// IsConstraint reports whether err violates the named constraint.
func IsConstraint(err error, name string) bool {
	pe, ok := PgError(err)
	return ok && pe.ConstraintName == name
}

// IsUniqueViolation reports a unique or exclusion violation.
func IsUniqueViolation(err error) bool {
	pe, ok := PgError(err)
	return ok && (pe.Code == "23505" || pe.Code == "23P01")
}

// IsNoRows reports sql.ErrNoRows.
func IsNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

// IsForeignKey reports a foreign key violation, optionally on a named constraint prefix.
func IsForeignKey(err error, prefix string) bool {
	pe, ok := PgError(err)
	return ok && pe.Code == "23503" && strings.HasPrefix(pe.ConstraintName, prefix)
}
