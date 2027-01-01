package postgres

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/pgerr"
)

// migrationSchema is the version table and its state table
// (docs/2026-12-29-design-migrations.md §2), in the database every store
// shares. No store owns them, so the schema check does not look at them.
const migrationSchema = `
CREATE TABLE IF NOT EXISTS arbor_migration (
    store      text NOT NULL,
    version    integer NOT NULL,
    name       text NOT NULL,
    checksum   text NOT NULL,
    kind       text NOT NULL,
    "floor"    text NOT NULL DEFAULT '',
    "release"  text NOT NULL DEFAULT '',
    started_at timestamptz NOT NULL,
    applied_at timestamptz,
    "binary"   text NOT NULL DEFAULT '',
    PRIMARY KEY (store, version)
);
CREATE TABLE IF NOT EXISTS arbor_migration_state (
    "key"  text PRIMARY KEY,
    value  text NOT NULL
);`

// MigrationSchema is the DDL of arbor_migration and arbor_migration_state.
func MigrationSchema() string { return migrationSchema }

// MigrationBackend is the migration runner's side of a Postgres database
// (domain.MigrationBackend). Its lock is a session advisory lock on a key
// made from the database's name (pg_try_advisory_lock, never waited for),
// held on one connection kept out of the pool until the lock is released:
// a migrator that dies drops it with its connection. Every statement of a
// run goes over that connection.
type MigrationBackend struct {
	pool *pgxpool.Pool

	mu   sync.Mutex
	conn *pgxpool.Conn
}

var _ domain.MigrationBackend = (*MigrationBackend)(nil)

// NewMigrationBackend is the backend over a pool on the database.
func NewMigrationBackend(pool *pgxpool.Pool) *MigrationBackend {
	return &MigrationBackend{pool: pool}
}

func (b *MigrationBackend) Driver() string { return domain.DriverPostgres }

// migrationQuerier is what a pool and a connection both are.
type migrationQuerier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

func (b *MigrationBackend) q() migrationQuerier {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil {
		return b.conn
	}
	return b.pool
}

func (b *MigrationBackend) Lock(ctx context.Context) (func(), error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil {
		return nil, domain.MigrateRunning("this process")
	}
	conn, err := b.pool.Acquire(ctx)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended('arbor_migrate:' || current_database(), 0))`).Scan(&got); err != nil {
		conn.Release()
		return nil, mapErr(ctx, err)
	}
	if !got {
		conn.Release()
		return nil, domain.MigrateRunning("another session holds the database's advisory lock")
	}
	b.conn = conn
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.conn == nil {
			return
		}
		// a lock that cannot be given back goes with its connection
		var released bool
		bg := context.WithoutCancel(ctx)
		if err := b.conn.QueryRow(bg, `SELECT pg_advisory_unlock(hashtextextended('arbor_migrate:' || current_database(), 0))`).Scan(&released); err != nil || !released {
			_ = b.conn.Conn().Close(bg)
		}
		b.conn.Release()
		b.conn = nil
	}, nil
}

func (b *MigrationBackend) tableExists(ctx context.Context, name string) (bool, error) {
	var n int
	err := b.q().QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = $1`, name).Scan(&n)
	if err != nil {
		return false, mapErr(ctx, err)
	}
	return n > 0, nil
}

func (b *MigrationBackend) Rows(ctx context.Context) ([]domain.MigrationRow, bool, error) {
	ok, err := b.tableExists(ctx, "arbor_migration")
	if err != nil || !ok {
		return nil, false, err
	}
	rs, err := b.q().Query(ctx, `SELECT store, version, name, checksum, kind, "floor", "release", started_at, applied_at, "binary" FROM arbor_migration ORDER BY store, version`)
	if err != nil {
		return nil, false, mapErr(ctx, err)
	}
	defer rs.Close()
	var rows []domain.MigrationRow
	for rs.Next() {
		var r domain.MigrationRow
		var kind string
		var applied *time.Time
		if err := rs.Scan(&r.Store, &r.Version, &r.Name, &r.Checksum, &kind, &r.Floor, &r.Release, &r.StartedAt, &applied, &r.Binary); err != nil {
			return nil, false, mapErr(ctx, err)
		}
		r.Kind = domain.MigrationKind(kind)
		r.StartedAt = r.StartedAt.UTC()
		if applied != nil {
			r.AppliedAt = applied.UTC()
		}
		rows = append(rows, r)
	}
	if err := rs.Err(); err != nil {
		return nil, false, mapErr(ctx, err)
	}
	return rows, true, nil
}

func (b *MigrationBackend) State(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	ok, err := b.tableExists(ctx, "arbor_migration_state")
	if err != nil || !ok {
		return out, err
	}
	rs, err := b.q().Query(ctx, `SELECT "key", value FROM arbor_migration_state`)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	defer rs.Close()
	for rs.Next() {
		var k, v string
		if err := rs.Scan(&k, &v); err != nil {
			return nil, mapErr(ctx, err)
		}
		out[k] = v
	}
	if err := rs.Err(); err != nil {
		return nil, mapErr(ctx, err)
	}
	return out, nil
}

// SetState writes one key of the version state (the archive write version).
func (b *MigrationBackend) SetState(ctx context.Context, key, value string) error {
	if _, err := b.q().Exec(ctx, `INSERT INTO arbor_migration_state ("key", value) VALUES ($1, $2) ON CONFLICT ("key") DO UPDATE SET value = excluded.value`, key, value); err != nil {
		return mapErr(ctx, err)
	}
	return nil
}

func (b *MigrationBackend) Ensure(ctx context.Context) error {
	if _, err := b.q().Exec(ctx, migrationSchema); err != nil {
		return mapErr(ctx, err)
	}
	return nil
}

const insertMigrationRow = `INSERT INTO arbor_migration (store, version, name, checksum, kind, "floor", "release", started_at, applied_at, "binary") VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

// pgTx is what a data step sees.
type pgTx struct{ tx pgx.Tx }

func (pgTx) Driver() string { return domain.DriverPostgres }

func (t pgTx) Exec(ctx context.Context, q string) error {
	_, err := t.tx.Exec(ctx, q)
	return err
}

// limits is the SET that puts a step's timeouts on the session (local
// when inside a transaction), empty when there are none.
func limits(local bool, t domain.MigrationTimeouts) string {
	set := "SET"
	if local {
		set = "SET LOCAL"
	}
	s := ""
	if t.Lock > 0 {
		s += fmt.Sprintf("%s lock_timeout = %d;", set, t.Lock.Milliseconds())
	}
	if t.Statement > 0 {
		s += fmt.Sprintf("%s statement_timeout = %d;", set, t.Statement.Milliseconds())
	}
	return s
}

func (b *MigrationBackend) Apply(ctx context.Context, step domain.MigrationStep) error {
	m, r := step.Migration, step.Row
	q := b.q()
	if m.NonTransactional {
		return b.applyOutside(ctx, step)
	}
	tx, err := q.Begin(ctx)
	if err != nil {
		return mapErr(ctx, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if l := limits(true, step.Timeouts); l != "" {
		if _, err := tx.Exec(ctx, l); err != nil {
			return mapErr(ctx, err)
		}
	}
	if step.SQL != "" {
		if _, err := tx.Exec(ctx, step.SQL); err != nil {
			return stepFail(ctx, m, err)
		}
	}
	if m.Data != nil {
		if err := m.Data(ctx, pgTx{tx}); err != nil {
			return stepFail(ctx, m, err)
		}
	}
	if _, err := tx.Exec(ctx, insertMigrationRow, r.Store, r.Version, r.Name, r.Checksum, string(r.Kind), r.Floor, r.Release, r.StartedAt, nullTime(r.AppliedAt), r.Binary); err != nil {
		return rowFail(ctx, err)
	}
	if err := noteRelease(ctx, tx, r); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return mapErr(ctx, err)
	}
	return nil
}

// applyOutside is a non-transactional step: the unfinished row first (kept
// if one is there), each statement alone on one connection under the step's
// limits, the finished row last.
func (b *MigrationBackend) applyOutside(ctx context.Context, step domain.MigrationStep) (err error) {
	r := step.Row
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	if conn == nil {
		conn, err = b.pool.Acquire(ctx)
		if err != nil {
			return mapErr(ctx, err)
		}
		defer conn.Release()
	}
	if err := insertBegun(ctx, conn, r); err != nil {
		return err
	}
	if l := limits(false, step.Timeouts); l != "" {
		if _, err := conn.Exec(ctx, l); err != nil {
			return mapErr(ctx, err)
		}
		// the limits are the session's: given back so a pooled connection
		// carries none of them away
		defer func() {
			if _, rerr := conn.Exec(context.WithoutCancel(ctx), `RESET lock_timeout; RESET statement_timeout`); rerr != nil {
				_ = conn.Conn().Close(context.WithoutCancel(ctx))
			}
		}()
	}
	for _, stmt := range domain.SplitStatements(step.SQL) {
		if _, err := conn.Exec(ctx, stmt); err != nil {
			return stepFail(ctx, step.Migration, err)
		}
	}
	return finishStep(ctx, conn, step)
}

var _ domain.MigrationBackfillBackend = (*MigrationBackend)(nil)

// insertBegun writes the step's unfinished row, kept if one is there.
func insertBegun(ctx context.Context, q migrationQuerier, r domain.MigrationRow) error {
	if _, err := q.Exec(ctx, `INSERT INTO arbor_migration (store, version, name, checksum, kind, "floor", "release", started_at, applied_at, "binary") VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULL, $9) ON CONFLICT (store, version) DO NOTHING`,
		r.Store, r.Version, r.Name, r.Checksum, string(r.Kind), r.Floor, r.Release, r.StartedAt, r.Binary); err != nil {
		return mapErr(ctx, err)
	}
	return nil
}

// finishStep marks the step's row finished and notes its release.
func finishStep(ctx context.Context, q migrationQuerier, step domain.MigrationStep) error {
	r := step.Row
	tx, err := q.Begin(ctx)
	if err != nil {
		return mapErr(ctx, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `UPDATE arbor_migration SET applied_at = $1, "binary" = $2 WHERE store = $3 AND version = $4`, step.Now(), r.Binary, r.Store, r.Version); err != nil {
		return mapErr(ctx, err)
	}
	if err := noteRelease(ctx, tx, r); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return mapErr(ctx, err)
	}
	return nil
}

// BeginBackfill records a data step in batches as begun: its unfinished row,
// kept if one is there.
func (b *MigrationBackend) BeginBackfill(ctx context.Context, step domain.MigrationStep) error {
	return insertBegun(ctx, b.q(), step.Row)
}

// FinishBackfill records the step as finished.
func (b *MigrationBackend) FinishBackfill(ctx context.Context, step domain.MigrationStep) error {
	return finishStep(ctx, b.q(), step)
}

var _ domain.MigrationAnalyzer = (*MigrationBackend)(nil)

// Analyze runs ANALYZE on the tables, one statement, outside any
// transaction of the step (which has committed): a table that gained a
// column or an index has no statistics until then (docs/2026-12-29-design-
// migrations.md §3). A name may be schema-qualified.
func (b *MigrationBackend) Analyze(ctx context.Context, tables []string) error {
	ids := make([]string, len(tables))
	for i, t := range tables {
		ids[i] = pgx.Identifier(strings.Split(t, ".")).Sanitize()
	}
	if _, err := b.q().Exec(ctx, "ANALYZE "+strings.Join(ids, ", ")); err != nil {
		return mapErr(ctx, err)
	}
	return nil
}

func noteRelease(ctx context.Context, tx pgx.Tx, r domain.MigrationRow) error {
	if r.Release == "" {
		return nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO arbor_migration_state ("key", value) VALUES ($1, $2) ON CONFLICT ("key") DO UPDATE SET value = excluded.value`, domain.MigrationStateRelease, r.Release); err != nil {
		return mapErr(ctx, err)
	}
	return nil
}

// stepFail is a migration's own statement failing: the server's answer to
// text a person wrote, a defect of the migration, unless the store could not
// be reached or the step waited past its limits (lock_timeout 55P03,
// statement_timeout 57014), which a later run may not meet.
func stepFail(ctx context.Context, m domain.Migration, err error) error {
	if domain.As(err) != nil {
		return err
	}
	class, pe := pgerr.Classify(ctx, err)
	switch {
	case class == storeerr.Unavailable:
		return domain.Unavailable("postgres unavailable: migration step", err)
	case class == storeerr.Driver && pe.Code == "55P03":
		return domain.Unavailable(fmt.Sprintf("migration %s/%d %s waited for a lock past its lock_timeout and was undone; run it again when the long transaction is over", m.Store, m.Version, m.Name), err)
	case class == storeerr.Driver && pe.Code == "57014":
		return domain.Unavailable(fmt.Sprintf("migration %s/%d %s ran past its statement_timeout and was undone", m.Store, m.Version, m.Name), err)
	}
	return domain.Internal(fmt.Sprintf("migration %s/%d %s failed", m.Store, m.Version, m.Name), err)
}

// rowFail is the version row's insert failing: a second migrator that wrote
// the same version (a lock bypassed or lost) is a migration running.
func rowFail(ctx context.Context, err error) error {
	if class, pe := pgerr.Classify(ctx, err); class == storeerr.Driver && pe.Code == "23505" {
		return domain.MigrateRunning("this version is already recorded")
	}
	return mapErr(ctx, err)
}
