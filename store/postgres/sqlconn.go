package postgres

import (
	"context"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
)

// SQLConn is the node's database as the recrypt walks it (domain.SQLConn,
// docs/2026-12-26-design-content-encryption.md wave C10): the statements the
// engine writes with ? for an argument, numbered here for PostgreSQL, over the
// kernel's pool.
func (s *CoordinationStore) SQLConn() domain.SQLConn { return Conn(s.pool) }

// Conn is a pool (the node's, which a module's store shares) as the recrypt
// walks it.
func Conn(pool *pgxpool.Pool) domain.SQLConn {
	return &pgConn{q: pool, begin: pool.Begin, exec: func(ctx context.Context, sql string, args ...any) (int64, error) {
		tag, err := pool.Exec(ctx, sql, args...)
		return tag.RowsAffected(), err
	}}
}

type pgConn struct {
	q interface {
		Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	}
	exec  func(ctx context.Context, sql string, args ...any) (int64, error)
	begin func(ctx context.Context) (pgx.Tx, error)
}

// numbered is q with each ? an argument placeholder $1, $2, …; a ? inside a
// quoted literal is not one (the engine writes none).
func numbered(q string) string {
	var b strings.Builder
	n := 0
	for i := 0; i < len(q); i++ {
		if q[i] == '?' {
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
			continue
		}
		b.WriteByte(q[i])
	}
	return b.String()
}

func (c *pgConn) Postgres() bool { return true }

type pgRows struct{ pgx.Rows }

func (r pgRows) Close() { r.Rows.Close() }

func (c *pgConn) Query(ctx context.Context, q string, args ...any) (domain.SQLRows, error) {
	rows, err := c.q.Query(ctx, numbered(q), args...)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	return pgRows{rows}, nil
}

func (c *pgConn) Exec(ctx context.Context, q string, args ...any) (int64, error) {
	n, err := c.exec(ctx, numbered(q), args...)
	if err != nil {
		return 0, mapErr(ctx, err)
	}
	return n, nil
}

func (c *pgConn) InTx(ctx context.Context, f func(domain.SQLConn) error) error {
	if c.begin == nil {
		return f(c) // already in a transaction
	}
	tx, err := c.begin(ctx)
	if err != nil {
		return mapErr(ctx, err)
	}
	inner := &pgConn{q: tx, exec: func(ctx context.Context, sql string, args ...any) (int64, error) {
		tag, err := tx.Exec(ctx, sql, args...)
		return tag.RowsAffected(), err
	}}
	if err := f(inner); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return mapErr(ctx, err)
	}
	return nil
}
