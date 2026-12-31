package arbor_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/store/sqlite"
)

func TestNodeVersionCheckSQLite(t *testing.T) {
	runNodeVersionScenarios(t, sqliteVersionDB)
}

// sqliteVersionDB is one fresh, empty SQLite file for a scenario.
func sqliteVersionDB(t *testing.T) versionDB {
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")
	exec := func(t *testing.T, q string) {
		db, err := sql.Open("sqlite", path)
		require.NoError(t, err)
		defer db.Close()
		_, err = db.Exec(q)
		require.NoError(t, err)
	}
	return versionDB{
		exec: exec,
		cfg:  arbor.Config{Store: "sqlite:" + path, Ephemeral: "memory", DataDir: dir},
		versionRows: func(t *testing.T) []domain.MigrationRow {
			s, err := sqlite.OpenBeside(path)
			require.NoError(t, err)
			defer s.Close()
			rows, exists, err := sqlite.NewMigrationBackend(s.DB(), path).Rows(context.Background())
			require.NoError(t, err)
			if !exists {
				return nil
			}
			return rows
		},
		dropAgentColumn: func(t *testing.T) { exec(t, `ALTER TABLE agent DROP COLUMN last_session_step`) },
	}
}

// The boot path, not only OpenStores: arbor.New with a history refuses a
// database that is behind it, before it serves anything.
func TestNodeBootRefusesADatabaseBehindItsHistory(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg := arbor.Config{Store: "sqlite:" + filepath.Join(dir, "arbor.db"), Ephemeral: "memory", DataDir: dir}
	require.NoError(t, arbor.Migrate(ctx, cfg, arbor.WithMigrations(migratetest.Synth()[:2])))
	_, err := arbor.New(ctx, cfg, arbor.WithSchemaMigrations(migratetest.Synth()))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeSchemaBehind), "%v", err)
	assert.Contains(t, err.Error(), "arbor admin migrate")
}
