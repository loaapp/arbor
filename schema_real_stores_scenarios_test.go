package arbor_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
)

// The real stores' versions (docs/2026-12-29-design-migrations.md §10, wave
// M3): every store lists a baseline, an empty database bootstraps to versioned
// rows, a node boots on it, the shape check still passes, and M2's refusals
// fire for real stores. The same scenarios on each driver; SQLite's run is
// schema_real_stores_test.go, Postgres's schema_real_stores_integration_test.go.

var realStores = []string{"secrets", "kernel", "catalog", "directory", "artifacts", "coding", "connections", "memory", "outbound", "quality", "schedules"}

// bootNode boots a whole node (every store opened, every shape checked) on
// the database and stops it.
func bootNode(ctx context.Context, db versionDB) error {
	app, err := arbor.New(ctx, db.cfg)
	if err != nil {
		return err
	}
	return app.Stores.Close(ctx)
}

func requireVersioned(t *testing.T, rows []domain.MigrationRow) {
	t.Helper()
	got := map[string]domain.MigrationRow{}
	for _, r := range rows {
		assert.Equal(t, 1, r.Version, "%s: one migration each, the baseline", r.Store)
		assert.True(t, r.Applied(), r.Store)
		assert.Equal(t, domain.MigrationBaseline, r.Kind, r.Store)
		assert.Equal(t, "baseline", r.Name, r.Store)
		assert.NotEmpty(t, r.Checksum, r.Store)
		got[r.Store] = r
	}
	for _, s := range realStores {
		assert.Contains(t, got, s, "a version row for every store")
	}
	assert.Len(t, rows, len(realStores))
}

// runRealStoreScenarios runs on a database as it is made: bootsEmpty says
// whether a node bootstraps an empty database itself (SQLite) or the
// database is made by `arbor admin migrate` (Postgres, where a node only
// connects).
func runRealStoreScenarios(t *testing.T, fresh func(t *testing.T) versionDB, bootsEmpty bool) {
	ctx := context.Background()

	t.Run("an empty database becomes versioned rows and a node boots on it", func(t *testing.T) {
		db := fresh(t)
		if bootsEmpty {
			require.NoError(t, bootNode(ctx, db))
		} else {
			err := bootNode(ctx, db)
			de := requireRefusal(t, err, domain.CodeSchemaBehind, "arbor admin migrate")
			assert.NotNil(t, de)
			assert.Nil(t, db.versionRows(t), "a node writes no version row on Postgres")
			require.NoError(t, arbor.Migrate(ctx, db.cfg))
			require.NoError(t, bootNode(ctx, db), "the shape check passes on a migrated database")
		}
		requireVersioned(t, db.versionRows(t))
		before := db.versionRows(t)
		require.NoError(t, bootNode(ctx, db), "and a second boot")
		assert.Equal(t, before, db.versionRows(t), "a boot changes no row")
	})

	t.Run("migrate on a versioned database has nothing to do, and on an empty one makes every row", func(t *testing.T) {
		db := fresh(t)
		rep, err := arbor.MigrateReport(ctx, db.cfg)
		require.NoError(t, err)
		assert.Len(t, rep.Applied, len(realStores))
		requireVersioned(t, db.versionRows(t))
		again, err := arbor.MigrateReport(ctx, db.cfg)
		require.NoError(t, err)
		assert.Empty(t, again.Applied)
		_, err = arbor.MigrateCheck(ctx, db.cfg)
		require.NoError(t, err)
		require.NoError(t, bootNode(ctx, db))
	})

	t.Run("behind: a store with no row is refused, naming it", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg))
		db.exec(t, `DELETE FROM arbor_migration WHERE store = 'secrets'`)
		err := bootNode(ctx, db)
		requireRefusal(t, err, domain.CodeSchemaBehind, "arbor admin migrate", "secrets", "version 0", "needs 1")
		require.NoError(t, arbor.Migrate(ctx, db.cfg))
		require.NoError(t, bootNode(ctx, db))
	})

	t.Run("diverged: a changed checksum is refused, naming the store", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg))
		db.exec(t, `UPDATE arbor_migration SET checksum = 'beef' WHERE store = 'quality'`)
		err := bootNode(ctx, db)
		requireRefusal(t, err, domain.CodeSchemaDiverged, "quality", "arbor admin migrate --plan")
	})

	t.Run("ahead: a store above the binary's version past its floor is refused", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg))
		db.exec(t, `INSERT INTO arbor_migration (store, version, name, checksum, kind, "floor", "release", started_at, applied_at, "binary")
			SELECT 'directory', 2, 'next', 'cafe', 'contract', 'v9.0.0', 'v9.0.0', started_at, applied_at, 'test' FROM arbor_migration WHERE store = 'directory'`)
		err := bootNode(ctx, db)
		requireRefusal(t, err, domain.CodeSchemaAhead, "directory", "v9.0.0")
	})

	t.Run("unversioned: tables and no version table is refused", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg))
		db.exec(t, `DROP TABLE arbor_migration`)
		err := bootNode(ctx, db)
		requireRefusal(t, err, domain.CodeSchemaUnversioned, "predates the migration path")
	})

	t.Run("the shape check still decides at the right version", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg))
		require.NoError(t, bootNode(ctx, db))
		db.dropAgentColumn(t)
		err := bootNode(ctx, db)
		requireRefusal(t, err, domain.CodeSchemaOutdated)
	})
}
