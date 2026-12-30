package sqlite_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/store/sqlite"
)

// liteDatabase is a SQLite file as the contract suite reaches it: each
// Backend is its own handle on the file, as a second process's would be.
type liteDatabase struct {
	path string
	db   *sql.DB // the test's own handle, for reads and edits
}

func newLiteDatabase(t *testing.T) *liteDatabase {
	t.Helper()
	path := filepath.Join(t.TempDir(), "arbor.db")
	return &liteDatabase{path: path, db: openRaw(t, path)}
}

// openRaw is a handle on the file with the node's pragmas and none of the
// kernel's schema: the runner needs none of it, and applying the kernel's
// tables to every handle of every test is what made the suite slow.
func openRaw(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func (d *liteDatabase) Backend(t *testing.T) domain.MigrationBackend {
	t.Helper()
	return sqlite.NewMigrationBackend(openRaw(t, d.path), d.path)
}

func (d *liteDatabase) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, d.db.QueryRow(q, args...).Scan(&n))
	return n
}

func (d *liteDatabase) HasTable(t *testing.T, name string) bool {
	return d.count(t, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name) > 0
}
func (d *liteDatabase) HasColumn(t *testing.T, table, column string) bool {
	return d.count(t, `SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, table, column) > 0
}
func (d *liteDatabase) HasIndex(t *testing.T, name string) bool {
	return d.count(t, `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, name) > 0
}
func (d *liteDatabase) Fix(t *testing.T) {
	_, err := d.db.Exec(`CREATE TABLE synth_blocker (id INTEGER)`)
	require.NoError(t, err)
}
func (d *liteDatabase) DeleteRow(t *testing.T, store string, version int) {
	_, err := d.db.Exec(`DELETE FROM arbor_migration WHERE store = ? AND version = ?`, store, version)
	require.NoError(t, err)
}
func (d *liteDatabase) SetAppliedAt(t *testing.T, store string, version int, at time.Time) {
	_, err := d.db.Exec(`UPDATE arbor_migration SET applied_at = ? WHERE store = ? AND version = ?`, at.UnixMicro(), store, version)
	require.NoError(t, err)
}

func TestMigrationBackendContract(t *testing.T) {
	migratetest.Run(t, migratetest.Harness{New: func(t *testing.T) migratetest.Database { return newLiteDatabase(t) }})
}

func runner(b domain.MigrationBackend) *domain.Migrator {
	return domain.NewMigrator(b, fixedClock{time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)}, "test", domain.MigrateOptions{})
}

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

// The lock is the node's own lock beside the file: a node holding the file
// refuses a migration, and a migration holds the file against a second.
func TestMigrationIsRefusedWhileANodeHoldsTheFile(t *testing.T) {
	ctx := context.Background()
	d := newLiteDatabase(t)
	node, err := sqlite.Open(d.path) // a node: takes the lock beside the file
	require.NoError(t, err)

	_, err = runner(d.Backend(t)).Apply(ctx, migratetest.Synth())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateRunning), "%v", err)
	assert.False(t, d.HasTable(t, "synth_item"))

	require.NoError(t, node.Close())
	_, err = runner(d.Backend(t)).Apply(ctx, migratetest.Synth())
	require.NoError(t, err, "the node closed")
}

// A migration holds the lock for its run, and a node's Open does not stop it
// (one process per file stays the operator's to keep) but Running says so.
func TestMigrationHoldsTheNodesLock(t *testing.T) {
	ctx := context.Background()
	d := newLiteDatabase(t)
	b := d.Backend(t)
	release, err := b.Lock(ctx)
	require.NoError(t, err)
	_, running := sqlite.Running(d.path)
	assert.True(t, running, "a migrator holds what a node holds, so a clone is refused too")
	_, err = b.Lock(ctx)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateRunning), "the same handle twice: %v", err)
	release()
	_, running = sqlite.Running(d.path)
	assert.False(t, running)
}

// The version table has the shape the design names.
func TestMigrationTableShape(t *testing.T) {
	d := newLiteDatabase(t)
	require.NoError(t, d.Backend(t).Ensure(context.Background()))
	for _, c := range []string{"store", "version", "name", "checksum", "kind", "floor", "release", "started_at", "applied_at", "binary"} {
		assert.True(t, d.HasColumn(t, "arbor_migration", c), c)
	}
	for _, c := range []string{"key", "value"} {
		assert.True(t, d.HasColumn(t, "arbor_migration_state", c), c)
	}
	require.NoError(t, d.Backend(t).Ensure(context.Background()), "idempotent")
}

// A failure of the file itself is unavailable, not a migration's defect.
func TestMigrationOnAClosedDatabaseIsUnavailable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "closed.db")
	db := openRaw(t, path)
	b := sqlite.NewMigrationBackend(db, path)
	require.NoError(t, db.Close())
	_, err := runner(b).Apply(context.Background(), migratetest.Synth())
	require.Error(t, err)
	assert.True(t, domain.IsRetryable(err), "%v", err)
}
