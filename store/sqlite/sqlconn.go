package sqlite

import (
	"context"
	"database/sql"

	"github.com/loaapp/arbor/domain"
)

// SQLConn is the node's database as the recrypt walks it
// (domain.SQLConn, docs/2026-12-26-design-content-encryption.md wave C10):
// the statements the engine writes with ? for an argument, over the store's
// one connection. A caller never holds a transaction while it waits on
// anything else.
func (s *Store) SQLConn() domain.SQLConn { return sqlConn{s.db} }

// Conn is a database handle (the node's, which a module's store shares) as the
// recrypt walks it.
func Conn(db *sql.DB) domain.SQLConn { return sqlConn{db} }

type sqlConn struct{ db *sql.DB }

type execer interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

func (c sqlConn) Postgres() bool { return false }

func (c sqlConn) Query(ctx context.Context, q string, args ...any) (domain.SQLRows, error) {
	return queryOn(ctx, c.db, q, args)
}

func (c sqlConn) Exec(ctx context.Context, q string, args ...any) (int64, error) {
	return execOn(ctx, c.db, q, args)
}

func (c sqlConn) InTx(ctx context.Context, f func(domain.SQLConn) error) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(ctx, "recrypt begin", err)
	}
	if err := f(txConn{tx}); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fail(ctx, "recrypt commit", err)
	}
	return nil
}

type txConn struct{ tx *sql.Tx }

func (c txConn) Postgres() bool { return false }
func (c txConn) Query(ctx context.Context, q string, args ...any) (domain.SQLRows, error) {
	return queryOn(ctx, c.tx, q, args)
}
func (c txConn) Exec(ctx context.Context, q string, args ...any) (int64, error) {
	return execOn(ctx, c.tx, q, args)
}
func (c txConn) InTx(ctx context.Context, f func(domain.SQLConn) error) error { return f(c) }

type sqlRows struct{ *sql.Rows }

func (r sqlRows) Close() { _ = r.Rows.Close() }

func queryOn(ctx context.Context, e execer, q string, args []any) (domain.SQLRows, error) {
	rows, err := e.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fail(ctx, "recrypt query", err)
	}
	return sqlRows{rows}, nil
}

func execOn(ctx context.Context, e execer, q string, args []any) (int64, error) {
	res, err := e.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, fail(ctx, "recrypt exec", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}
