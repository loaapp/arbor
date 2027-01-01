package sqlite_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/sqlite"
)

// The table rebuild (docs/2026-12-29-design-migrations.md §8): SQLite cannot
// change a column's type or a constraint in place, so a migration creates
// the new table, copies, drops the old one and renames. domain.TableRebuild
// makes the statements; the runner's SQLite backend keeps foreign keys off
// for the step and checks them before it commits.

const rebuildBaseline = `
CREATE TABLE parent (id TEXT PRIMARY KEY, body TEXT, extra INTEGER);
CREATE INDEX parent_body_idx ON parent (body);
CREATE TABLE child (id TEXT PRIMARY KEY, parent_id TEXT NOT NULL REFERENCES parent (id));
CREATE VIEW parent_view AS SELECT id, body FROM parent;`

func rebuildHistory(rb domain.TableRebuild) []domain.Migration {
	both := func(s, p string) map[string]string {
		return map[string]string{domain.DriverSQLite: s, domain.DriverPostgres: p}
	}
	return []domain.Migration{
		{Store: "rb", Version: 1, Name: "baseline", Kind: domain.MigrationBaseline, SQL: both(rebuildBaseline, rebuildBaseline)},
		{Store: "rb", Version: 2, Name: "tighten_parent", Kind: domain.MigrationData,
			SQL:  both("", "ALTER TABLE parent ALTER COLUMN body SET NOT NULL;"),
			Data: rb.Step},
	}
}

func tighten() domain.TableRebuild {
	return domain.TableRebuild{
		Table:   "parent",
		Create:  `CREATE TABLE parent (id TEXT PRIMARY KEY, body TEXT NOT NULL)`,
		Columns: []string{"id", "body"},
		Copy:    map[string]string{"body": "coalesce(body, '')"},
		After:   []string{`CREATE INDEX parent_body_idx ON parent (body)`},
	}
}

func openRebuildFile(t *testing.T, foreignKeys bool) (*sqlite.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "arbor.db")
	s, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	if foreignKeys {
		_, err = s.DB().Exec(`PRAGMA foreign_keys = ON`)
		require.NoError(t, err)
	}
	return s, path
}

func scalar[T any](t *testing.T, db *sql.DB, q string) T {
	t.Helper()
	var v T
	require.NoError(t, db.QueryRow(q).Scan(&v))
	return v
}

func TestARebuildKeepsTheRowsTheIndexTheViewAndTheForeignKeys(t *testing.T) {
	ctx := context.Background()
	s, path := openRebuildFile(t, true)
	run := func(ms []domain.Migration) error {
		_, err := runner(sqlite.NewMigrationBackend(s.DB(), path)).Apply(ctx, ms)
		return err
	}
	h := rebuildHistory(tighten())
	require.NoError(t, run(h[:1]))
	_, err := s.DB().Exec(`INSERT INTO parent VALUES ('p1', 'one', 1), ('p2', NULL, 2); INSERT INTO child VALUES ('c1', 'p1'), ('c2', 'p2')`)
	require.NoError(t, err)

	require.NoError(t, run(h))

	assert.Equal(t, 2, scalar[int](t, s.DB(), `SELECT count(*) FROM parent`))
	assert.Equal(t, "", scalar[string](t, s.DB(), `SELECT body FROM parent WHERE id = 'p2'`), "the copy's expression ran")
	assert.Equal(t, 2, scalar[int](t, s.DB(), `SELECT count(*) FROM child`), "the child rows survived the drop of their parent table")
	assert.Equal(t, 2, scalar[int](t, s.DB(), `SELECT count(*) FROM parent_view`), "the view still reads the table")
	assert.Equal(t, 1, scalar[int](t, s.DB(), `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'parent_body_idx'`))
	assert.Equal(t, 0, scalar[int](t, s.DB(), `SELECT count(*) FROM sqlite_master WHERE name = 'parent__rebuild'`), "no temporary table is left")
	assert.Contains(t, scalar[string](t, s.DB(), `SELECT sql FROM sqlite_master WHERE name = 'parent'`), "NOT NULL")
	assert.Contains(t, scalar[string](t, s.DB(), `SELECT sql FROM sqlite_master WHERE name = 'child'`), "REFERENCES parent", "the child still names its parent, not the temporary table")
	assert.Equal(t, 1, scalar[int](t, s.DB(), `PRAGMA foreign_keys`), "the runner gave foreign keys back")
	rs, err := s.DB().Query(`PRAGMA foreign_key_check`)
	require.NoError(t, err)
	defer rs.Close()
	assert.False(t, rs.Next(), "no foreign key is broken")
}

func TestARebuildThatBreaksAForeignKeyIsRefusedAndLeavesNothing(t *testing.T) {
	ctx := context.Background()
	s, path := openRebuildFile(t, true)
	run := func(ms []domain.Migration) error {
		_, err := runner(sqlite.NewMigrationBackend(s.DB(), path)).Apply(ctx, ms)
		return err
	}
	rb := tighten()
	rb.Copy["id"] = "id || 'x'" // the child rows now name a parent that is not there
	h := rebuildHistory(rb)
	require.NoError(t, run(h[:1]))
	_, err := s.DB().Exec(`INSERT INTO parent VALUES ('p1', 'one', 1); INSERT INTO child VALUES ('c1', 'p1')`)
	require.NoError(t, err)

	err = run(h)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "foreign key")
	assert.Equal(t, "p1", scalar[string](t, s.DB(), `SELECT id FROM parent`), "the rebuild rolled back")
	assert.Equal(t, 0, scalar[int](t, s.DB(), `SELECT count(*) FROM sqlite_master WHERE name = 'parent__rebuild'`))
	assert.Equal(t, 1, scalar[int](t, s.DB(), `PRAGMA foreign_keys`), "foreign keys are back on after a failure too")
	rows, _, err := sqlite.NewMigrationBackend(s.DB(), path).Rows(ctx)
	require.NoError(t, err)
	assert.Len(t, rows, 1, "version 2 is not recorded")
}

func TestARebuildOnADatabaseWithForeignKeysOffNeedsNoCare(t *testing.T) {
	ctx := context.Background()
	s, path := openRebuildFile(t, false)
	h := rebuildHistory(tighten())
	_, err := runner(sqlite.NewMigrationBackend(s.DB(), path)).Apply(ctx, h)
	require.NoError(t, err)
	assert.Equal(t, 0, scalar[int](t, s.DB(), `PRAGMA foreign_keys`), "off stays off")
}

func TestARebuildIsAPostgresNoOp(t *testing.T) {
	// the rebuild is SQLite's; a migration that has one carries Postgres's ALTER in its
	// Postgres SQL, and the data step does nothing there
	called := 0
	tx := driverTx{driver: domain.DriverPostgres, exec: func(string) { called++ }}
	require.NoError(t, tighten().Step(context.Background(), tx))
	assert.Zero(t, called)
	tx.driver = domain.DriverSQLite
	require.NoError(t, tighten().Step(context.Background(), tx))
	assert.Equal(t, 8, called)
}

type driverTx struct {
	driver string
	exec   func(string)
}

func (d driverTx) Driver() string { return d.driver }
func (d driverTx) Exec(_ context.Context, q string) error {
	d.exec(q)
	return nil
}
