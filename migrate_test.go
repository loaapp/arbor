package arbor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/store/sqlite"
)

// `arbor admin migrate` on a SQLite file, over the runner, with the
// synthetic history standing in for real migrations until the baseline.

func migrateConfig(t *testing.T) (Config, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "arbor.db")
	return Config{Store: "sqlite:" + path}, path
}

func migrationRows(t *testing.T, path string) []domain.MigrationRow {
	t.Helper()
	s, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	defer s.Close()
	rows, exists, err := sqlite.NewMigrationBackend(s.DB(), path).Rows(context.Background())
	require.NoError(t, err)
	if !exists {
		return nil
	}
	return rows
}

func TestMigrateSQLiteAppliesTheHistory(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth()), WithMigrateBinary("v-test")))

	rows := migrationRows(t, path)
	require.Len(t, rows, 3)
	assert.Equal(t, "v-test", rows[0].Binary)

	// the version table is no store's: the node's schema check does not see it
	s, err := sqlite.Open(path)
	require.NoError(t, err)
	require.NoError(t, checkSchema(ctx, s, "kernel"))
	require.NoError(t, s.Close(), "a node holds the file against a migration")

	// and a second run has nothing to do
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth())))
	assert.Len(t, migrationRows(t, path), 3)
}

func TestMigrateWithNoMigrationsOnlyMakesTheVersionTable(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	require.NoError(t, Migrate(ctx, cfg, WithMigrations([]domain.Migration{})))
	assert.Empty(t, migrationRows(t, path))
	s, err := sqlite.Open(path)
	require.NoError(t, err)
	defer s.Close()
	var n int
	require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 'arbor_migration'`).Scan(&n))
	assert.Equal(t, 1, n)
	require.NoError(t, checkSchema(ctx, s, "kernel"))
}

func TestMigratePlanWritesNothing(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	plan, err := MigratePlan(ctx, cfg, WithMigrations(migratetest.Synth()))
	require.NoError(t, err)
	assert.Len(t, plan.Stores[0].Steps, 3)
	assert.Contains(t, plan.Text(), "CREATE TABLE synth_item")
	_, err = os.Stat(path)
	assert.True(t, os.IsNotExist(err), "a plan creates no file")

	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth()[:1])))
	plan, err = MigratePlan(ctx, cfg, WithMigrations(migratetest.Synth()))
	require.NoError(t, err)
	assert.Len(t, plan.Stores[0].Steps, 2, "versions 2 and 3 are left")
	assert.Len(t, migrationRows(t, path), 1, "a plan applied nothing")
}

func TestMigrateIsRefusedWhileANodeHoldsTheFile(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	node, err := sqlite.Open(path)
	require.NoError(t, err)
	err = Migrate(ctx, cfg, WithMigrations(migratetest.Synth()))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateRunning), "%v", err)
	assert.Contains(t, err.Error(), "pid")
	require.NoError(t, node.Close())
	assert.Empty(t, migrationRows(t, path))
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth())))
}

func TestMigrateRefusesADatabaseAheadOrDiverged(t *testing.T) {
	ctx := context.Background()
	cfg, _ := migrateConfig(t)
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth())))

	err := Migrate(ctx, cfg, WithMigrations(migratetest.Synth()[:2]))
	assert.True(t, domain.HasCode(err, domain.CodeSchemaAhead), "%v", err)
	err = Migrate(ctx, cfg, WithMigrations(migratetest.SynthEdited()))
	assert.True(t, domain.HasCode(err, domain.CodeSchemaDiverged), "%v", err)
}

func TestMigrateAnInMemoryStoreIsInvalid(t *testing.T) {
	err := Migrate(context.Background(), Config{InMemory: true})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}
