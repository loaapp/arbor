package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

// migrationSchema is the version table and its state table
// (docs/2026-12-29-design-migrations.md §2): one row per migration a
// database has begun or applied, and the few facts that are not a
// migration. No store owns them, so the schema check does not look at them.
// "floor", "release", "binary" and "key" are quoted: words some SQL keeps.
const migrationSchema = `
CREATE TABLE IF NOT EXISTS arbor_migration (
    store      TEXT NOT NULL,
    version    INTEGER NOT NULL,
    name       TEXT NOT NULL,
    checksum   TEXT NOT NULL,
    kind       TEXT NOT NULL,
    "floor"    TEXT NOT NULL DEFAULT '',
    "release"  TEXT NOT NULL DEFAULT '',
    started_at INTEGER NOT NULL,
    applied_at INTEGER,
    "binary"   TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (store, version)
);
CREATE TABLE IF NOT EXISTS arbor_migration_state (
    "key"  TEXT PRIMARY KEY,
    value  TEXT NOT NULL
);`

// MigrationSchema is the DDL of arbor_migration and arbor_migration_state.
func MigrationSchema() string { return migrationSchema }

// MigrationBackend is the migration runner's side of a SQLite file
// (domain.MigrationBackend). Its lock is the node's lock beside the file
// (path + ".lock"): a node holding the file, or another migrator, refuses it
// with conflict.migrate_running.
type MigrationBackend struct {
	db   *sql.DB
	path string

	mu   sync.Mutex
	lock *os.File
	held bool // locked, for a path with no lock file (":memory:", no flock)
}

var _ domain.MigrationBackend = (*MigrationBackend)(nil)

// NewMigrationBackend is the backend over db, the handle of the file at
// path (a store's DB() from OpenBeside, which takes no lock itself).
func NewMigrationBackend(db *sql.DB, path string) *MigrationBackend {
	return &MigrationBackend{db: db, path: path}
}

func (b *MigrationBackend) Driver() string { return domain.DriverSQLite }

func (b *MigrationBackend) Lock(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, domain.Unavailable("migration lock", err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.lock != nil || b.held {
		return nil, domain.MigrateRunning("this process")
	}
	if b.path == ":memory:" || b.path == "" {
		b.held = true
	} else {
		f, held, pid, err := tryLock(b.path)
		if err != nil {
			return nil, fail(ctx, "sqlite migration lock", err)
		}
		if held {
			who := "a node or another migration"
			if pid > 0 {
				who += ", pid " + strconv.Itoa(pid)
			}
			return nil, domain.MigrateRunning(who)
		}
		b.lock, b.held = f, true
	}
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		unlockFile(b.lock)
		b.lock, b.held = nil, false
	}, nil
}

func (b *MigrationBackend) tableExists(ctx context.Context, name string) (bool, error) {
	var n int
	err := b.db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	if err != nil {
		return false, fail(ctx, "sqlite migration: look for "+name, err)
	}
	return n > 0, nil
}

func (b *MigrationBackend) Rows(ctx context.Context) ([]domain.MigrationRow, bool, error) {
	ok, err := b.tableExists(ctx, "arbor_migration")
	if err != nil || !ok {
		return nil, false, err
	}
	rs, err := b.db.QueryContext(ctx, `SELECT store, version, name, checksum, kind, "floor", "release", started_at, applied_at, "binary" FROM arbor_migration ORDER BY store, version`)
	if err != nil {
		return nil, false, fail(ctx, "sqlite migration: read arbor_migration", err)
	}
	defer rs.Close()
	var rows []domain.MigrationRow
	for rs.Next() {
		var r domain.MigrationRow
		var kind string
		var started int64
		var applied sql.NullInt64
		if err := rs.Scan(&r.Store, &r.Version, &r.Name, &r.Checksum, &kind, &r.Floor, &r.Release, &started, &applied, &r.Binary); err != nil {
			return nil, false, fail(ctx, "sqlite migration: scan arbor_migration", err)
		}
		r.Kind = domain.MigrationKind(kind)
		r.StartedAt = time.UnixMicro(started).UTC()
		if applied.Valid {
			r.AppliedAt = time.UnixMicro(applied.Int64).UTC()
		}
		rows = append(rows, r)
	}
	if err := rs.Err(); err != nil {
		return nil, false, fail(ctx, "sqlite migration: read arbor_migration", err)
	}
	return rows, true, nil
}

func (b *MigrationBackend) State(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	ok, err := b.tableExists(ctx, "arbor_migration_state")
	if err != nil || !ok {
		return out, err
	}
	rs, err := b.db.QueryContext(ctx, `SELECT "key", value FROM arbor_migration_state`)
	if err != nil {
		return nil, fail(ctx, "sqlite migration: read arbor_migration_state", err)
	}
	defer rs.Close()
	for rs.Next() {
		var k, v string
		if err := rs.Scan(&k, &v); err != nil {
			return nil, fail(ctx, "sqlite migration: scan arbor_migration_state", err)
		}
		out[k] = v
	}
	if err := rs.Err(); err != nil {
		return nil, fail(ctx, "sqlite migration: read arbor_migration_state", err)
	}
	return out, nil
}

// SetState writes one key of the version state (the archive write version).
func (b *MigrationBackend) SetState(ctx context.Context, key, value string) error {
	if _, err := b.db.ExecContext(ctx, `INSERT INTO arbor_migration_state ("key", value) VALUES (?, ?) ON CONFLICT ("key") DO UPDATE SET value = excluded.value`, key, value); err != nil {
		return fail(ctx, "sqlite migration: write arbor_migration_state", err)
	}
	return nil
}

func (b *MigrationBackend) Ensure(ctx context.Context) error {
	if _, err := b.db.ExecContext(ctx, migrationSchema); err != nil {
		return fail(ctx, "sqlite migration: create arbor_migration", err)
	}
	return nil
}

const insertRow = `INSERT INTO arbor_migration (store, version, name, checksum, kind, "floor", "release", started_at, applied_at, "binary") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

func micros(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UnixMicro()
}

// sqliteTx is what a data step sees.
type sqliteTx struct{ tx *sql.Tx }

func (sqliteTx) Driver() string { return domain.DriverSQLite }

func (t sqliteTx) Exec(ctx context.Context, q string) error {
	_, err := t.tx.ExecContext(ctx, q)
	return err
}

func (b *MigrationBackend) Apply(ctx context.Context, step domain.MigrationStep) error {
	m, r := step.Migration, step.Row
	if m.NonTransactional {
		return b.applyOutside(ctx, step)
	}
	// one connection for the step: the foreign_keys pragma belongs to the
	// connection and is a no-op inside a transaction, so a step that drops
	// and renames a table (domain.TableRebuild) has it off before the
	// transaction begins and checked, then restored, around it
	conn, err := b.db.Conn(ctx)
	if err != nil {
		return fail(ctx, "sqlite migration: take a connection", err)
	}
	defer conn.Close()
	var fk int
	if err := conn.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		return fail(ctx, "sqlite migration: read foreign_keys", err)
	}
	if fk == 1 {
		if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
			return fail(ctx, "sqlite migration: turn foreign keys off", err)
		}
		defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA foreign_keys = ON`) }()
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fail(ctx, "sqlite migration: begin", err)
	}
	defer func() { _ = tx.Rollback() }()
	if step.SQL != "" {
		if _, err := tx.ExecContext(ctx, step.SQL); err != nil {
			return stepFail(ctx, m, err)
		}
	}
	if m.Data != nil {
		if err := m.Data(ctx, sqliteTx{tx}); err != nil {
			return stepFail(ctx, m, err)
		}
	}
	if fk == 1 {
		if err := foreignKeyCheck(ctx, tx, m); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, insertRow, r.Store, r.Version, r.Name, r.Checksum, string(r.Kind), r.Floor, r.Release, r.StartedAt.UnixMicro(), micros(r.AppliedAt), r.Binary); err != nil {
		return rowFail(ctx, err)
	}
	if err := noteRelease(ctx, tx, r); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fail(ctx, "sqlite migration: commit", err)
	}
	return nil
}

// foreignKeyCheck fails a step that leaves a row naming a parent that is
// not there, with the first few offenders, before the step commits.
func foreignKeyCheck(ctx context.Context, tx *sql.Tx, m domain.Migration) error {
	rs, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return fail(ctx, "sqlite migration: foreign_key_check", err)
	}
	defer rs.Close()
	var broken []string
	for rs.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var fkid int
		if err := rs.Scan(&table, &rowid, &parent, &fkid); err != nil {
			return fail(ctx, "sqlite migration: read foreign_key_check", err)
		}
		if len(broken) < 5 {
			broken = append(broken, fmt.Sprintf("%s row %d has no parent in %s", table, rowid.Int64, parent))
		}
	}
	if err := rs.Err(); err != nil {
		return fail(ctx, "sqlite migration: read foreign_key_check", err)
	}
	if len(broken) > 0 {
		return domain.Internal(fmt.Sprintf("migration %s/%d %s would break a foreign key (%s); nothing was applied", m.Store, m.Version, m.Name, strings.Join(broken, "; ")), nil)
	}
	return nil
}

// applyOutside is a non-transactional step: the unfinished row first (kept
// if one is there), each statement as it is, the finished row last.
func (b *MigrationBackend) applyOutside(ctx context.Context, step domain.MigrationStep) error {
	if err := b.BeginBackfill(ctx, step); err != nil {
		return err
	}
	for _, stmt := range domain.SplitStatements(step.SQL) {
		if _, err := b.db.ExecContext(ctx, stmt); err != nil {
			return stepFail(ctx, step.Migration, err)
		}
	}
	return b.FinishBackfill(ctx, step)
}

var _ domain.MigrationBackfillBackend = (*MigrationBackend)(nil)

// BeginBackfill records the step as begun: its unfinished row, kept if one is
// there (the resume of a step a run did not finish).
func (b *MigrationBackend) BeginBackfill(ctx context.Context, step domain.MigrationStep) error {
	r := step.Row
	if _, err := b.db.ExecContext(ctx, `INSERT OR IGNORE INTO arbor_migration (store, version, name, checksum, kind, "floor", "release", started_at, applied_at, "binary") VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, ?)`,
		r.Store, r.Version, r.Name, r.Checksum, string(r.Kind), r.Floor, r.Release, r.StartedAt.UnixMicro(), r.Binary); err != nil {
		return fail(ctx, "sqlite migration: record the step as begun", err)
	}
	return nil
}

// FinishBackfill records the step as finished.
func (b *MigrationBackend) FinishBackfill(ctx context.Context, step domain.MigrationStep) error {
	r := step.Row
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(ctx, "sqlite migration: begin", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE arbor_migration SET applied_at = ?, "binary" = ? WHERE store = ? AND version = ?`, step.Now().UnixMicro(), r.Binary, r.Store, r.Version); err != nil {
		return fail(ctx, "sqlite migration: record the step as finished", err)
	}
	if err := noteRelease(ctx, tx, r); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fail(ctx, "sqlite migration: commit", err)
	}
	return nil
}

func noteRelease(ctx context.Context, tx *sql.Tx, r domain.MigrationRow) error {
	if r.Release == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO arbor_migration_state ("key", value) VALUES (?, ?) ON CONFLICT ("key") DO UPDATE SET value = excluded.value`, domain.MigrationStateRelease, r.Release); err != nil {
		return fail(ctx, "sqlite migration: record the schema release", err)
	}
	return nil
}

// stepFail is a migration's own statement failing: the database's answer to
// text a person wrote, which is a defect of the migration, unless the store
// could not be reached.
func stepFail(ctx context.Context, m domain.Migration, err error) error {
	if domain.As(err) != nil {
		return err
	}
	if class, _ := sqliteerr.Classify(ctx, err); class == storeerr.Unavailable {
		return domain.Unavailable("store unavailable: migration step", err)
	}
	return domain.Internal(fmt.Sprintf("migration %s/%d %s failed", m.Store, m.Version, m.Name), err)
}

// rowFail is the version row's insert failing: a second migrator that wrote
// the same version (a lock bypassed or lost) is a migration running.
func rowFail(ctx context.Context, err error) error {
	if class, se := sqliteerr.Classify(ctx, err); class == storeerr.Driver && (se.Code() == 1555 || se.Code() == 2067) {
		return domain.MigrateRunning("this version is already recorded")
	}
	return fail(ctx, "sqlite migration: record the step", err)
}
