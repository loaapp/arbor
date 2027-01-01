package cli

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/sqlite"
)

// arbor dev watch migrates its own file at start, after a backup
// (docs/2026-12-29-design-migrations.md §8, M-D5): the local node's data is
// the developer's, and the one SQLite database a node migrates itself.

func localDB(t *testing.T, project string) string {
	t.Helper()
	dir, err := localDataDir(project)
	require.NoError(t, err)
	return filepath.Join(dir, "arbor.db")
}

func editLocalDB(t *testing.T, path string, stmts ...string) {
	t.Helper()
	s, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	defer s.Close()
	for _, q := range stmts {
		_, err := s.DB().Exec(q)
		require.NoError(t, err, q)
	}
}

func countRows(t *testing.T, path, q string) int {
	t.Helper()
	s, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	defer s.Close()
	var n int
	var db *sql.DB = s.DB()
	require.NoError(t, db.QueryRow(q).Scan(&n))
	return n
}

func TestDevWatchMigratesItsOwnFileAfterABackup(t *testing.T) {
	newProject(t, "hello")
	t.Setenv(devPortEnv, "")
	mustArbor(t, "npm", "setup")
	port := strconv.Itoa(freePort(t))

	// the first start makes the database at this binary's version, with no backup to make
	_, errOut, err := runArbor(t, "", "dev", "watch", "--once", "--port", port)
	require.NoError(t, err, errOut)
	path := localDB(t, "hello")
	backups, _ := filepath.Glob(path + ".pre-migrate-*")
	assert.Empty(t, backups, "an up-to-date database is not backed up")
	assert.NotContains(t, errOut, "migrated")

	// a database one store behind: the catalog's version row is gone
	editLocalDB(t, path, `DELETE FROM arbor_migration WHERE store = 'catalog'`)
	behind := countRows(t, path, `SELECT count(*) FROM arbor_migration`)

	_, errOut, err = runArbor(t, "", "dev", "watch", "--once", "--port", port)
	require.NoError(t, err, errOut)
	backups, _ = filepath.Glob(path + ".pre-migrate-*")
	require.Len(t, backups, 1, errOut)
	assert.Contains(t, errOut, "migrated the local database")
	assert.Contains(t, errOut, backups[0], "and says where the backup is")
	assert.Equal(t, behind+1, countRows(t, path, `SELECT count(*) FROM arbor_migration`), "the missing version was applied")
	assert.Equal(t, behind, countRows(t, backups[0], `SELECT count(*) FROM arbor_migration`), "the backup is the file as it was")

	// and the next start has nothing to do
	_, errOut, err = runArbor(t, "", "dev", "watch", "--once", "--port", port)
	require.NoError(t, err, errOut)
	again, _ := filepath.Glob(path + ".pre-migrate-*")
	assert.Len(t, again, 1)
	assert.NotContains(t, errOut, "migrated the local database")
}

// A database from a newer Arbor is not the dev tool's to touch: it is refused as a node refuses
// it, and no backup is made.
func TestDevWatchRefusesADatabaseAheadWithoutBackingItUp(t *testing.T) {
	newProject(t, "hello")
	t.Setenv(devPortEnv, "")
	mustArbor(t, "npm", "setup")
	port := strconv.Itoa(freePort(t))
	_, errOut, err := runArbor(t, "", "dev", "watch", "--once", "--port", port)
	require.NoError(t, err, errOut)
	path := localDB(t, "hello")
	editLocalDB(t, path, `INSERT INTO arbor_migration (store, version, name, checksum, kind, "floor", "release", started_at, applied_at, "binary") VALUES ('catalog', 2, 'later', 'x', 'expand', 'v99.0.0', 'v99.0.0', 1, 1, 'v99')`)

	_, errOut, err = runArbor(t, "", "dev", "watch", "--once", "--port", port)
	require.Error(t, err)
	assert.Contains(t, err.Error()+errOut, "schema_ahead")
	backups, _ := filepath.Glob(path + ".pre-migrate-*")
	assert.Empty(t, backups)
}
