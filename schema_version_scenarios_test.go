package arbor_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
)

// The node's version check (design §5), the same scenarios on every driver:
// a node opens a database only at its version, and each refusal names the
// command or the release to run. SQLite's run is schema_version_test.go,
// Postgres's schema_version_integration_test.go.

// versionDB is one fresh, empty database for a scenario.
type versionDB struct {
	cfg arbor.Config
	// versionRows are the rows of arbor_migration, nil when the table is
	// not there.
	versionRows func(t *testing.T) []domain.MigrationRow
	// exec runs a statement on the database, as a hand would.
	exec func(t *testing.T, q string)
	// dropAgentColumn takes agent.last_session_step away: the database as
	// an older Arbor made it, whose shape differs from this binary's.
	dropAgentColumn func(t *testing.T)
}

// openAt opens the node's kernel store on the database against history ms.
func openAt(ctx context.Context, db versionDB, ms []domain.Migration) error {
	if ms == nil {
		ms = []domain.Migration{} // no history, not the stores' own
	}
	st, err := arbor.OpenStoresWithMigrations(ctx, db.cfg, ms)
	if err != nil {
		return err
	}
	return st.Close(ctx)
}

func requireRefusal(t *testing.T, err error, code string, contains ...string) *domain.Error {
	t.Helper()
	require.Error(t, err)
	de := domain.As(err)
	require.NotNil(t, de, "%v", err)
	require.Equal(t, code, de.Code, "%v", err)
	assert.False(t, de.Retryable, "a refusal of this kind is not retried")
	for _, c := range contains {
		assert.Contains(t, de.Reason, c)
	}
	return de
}

func runNodeVersionScenarios(t *testing.T, fresh func(t *testing.T) versionDB) {
	ctx := context.Background()
	history := migratetest.Synth()

	t.Run("a database at the binary's version opens, and the open writes nothing", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg, arbor.WithMigrations(history)))
		before := db.versionRows(t)
		require.Len(t, before, 3)
		require.NoError(t, openAt(ctx, db, history))
		assert.Equal(t, before, db.versionRows(t), "the node applies nothing and changes no row")
	})

	t.Run("behind: refused, naming the command, the store and both versions", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg, arbor.WithMigrations(history[:2])))
		err := openAt(ctx, db, history)
		de := requireRefusal(t, err, domain.CodeSchemaBehind, "arbor admin migrate", migratetest.SynthStore, "version 2", "needs 3")
		assert.Len(t, db.versionRows(t), 2, "the node did not migrate")
		got := map[string]string{}
		for _, d := range de.Details {
			got[d.Field] = d.Value
		}
		assert.Equal(t, map[string]string{"store": migratetest.SynthStore, "found": "2", "wanted": "3"}, got)
		// and `migrate` brings it up, after which the node opens it
		require.NoError(t, arbor.Migrate(ctx, db.cfg, arbor.WithMigrations(history)))
		require.NoError(t, openAt(ctx, db, history))
	})

	t.Run("ahead past the floor: refused, naming the release to run", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg, arbor.WithMigrations(migratetest.SynthContract()), arbor.WithMigrateContract()))
		err := openAt(ctx, db, history[:2])
		requireRefusal(t, err, domain.CodeSchemaAhead, "v0.0.3", migratetest.SynthStore)
	})

	t.Run("ahead within the floor: opens", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg, arbor.WithMigrations(history)))
		require.NoError(t, openAt(ctx, db, history[:2]), "version 3's floor is v0.0.1 and this binary is v0.0.2")
		assert.Len(t, db.versionRows(t), 3)
	})

	// wave M6: a database ahead of the binary is compared as a subset; the
	// history stands for the kernel's, whose shape is the one compared
	kernel := migratetest.AsStore(history, "kernel")
	fleet := migratetest.AsStore(migratetest.SynthFleet(), "kernel")
	t.Run("ahead within the floor: a column the newer release added is no drift", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg, arbor.WithMigrations(kernel)))
		db.exec(t, `ALTER TABLE agent ADD COLUMN newer_release_note TEXT`)
		err := openAt(ctx, db, kernel[:2])
		if de := domain.As(err); de != nil {
			require.NoError(t, err, "%+v", de.Details)
		}
		require.NoError(t, err)
		// at the binary's own version the same column is drift, as before
		err = openAt(ctx, db, kernel)
		requireRefusal(t, err, domain.CodeSchemaOutdated)
	})

	t.Run("ahead within the floor: a column this binary reads that is gone is refused", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg, arbor.WithMigrations(kernel)))
		db.dropAgentColumn(t)
		de := requireRefusal(t, openAt(ctx, db, kernel[:2]), domain.CodeSchemaOutdated)
		var fields []string
		for _, d := range de.Details {
			fields = append(fields, d.Field)
		}
		assert.Contains(t, fields, "agent.last_session_step")
	})

	t.Run("a contract step not yet applied: the binary opens, and a column the next release keeps is no drift", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg, arbor.WithMigrations(fleet)))
		require.Len(t, db.versionRows(t), 2, "the contract step waits for its flag")
		db.exec(t, `ALTER TABLE agent ADD COLUMN newer_release_note TEXT`)
		require.NoError(t, openAt(ctx, db, fleet))
	})

	t.Run("unversioned: tables and no version table is refused, and the open makes none", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, openAt(ctx, db, nil), "a binary with no history made these tables, as before")
		require.Nil(t, db.versionRows(t))
		err := openAt(ctx, db, history)
		requireRefusal(t, err, domain.CodeSchemaUnversioned, "predates the migration path", "arbor admin migrate")
		assert.Nil(t, db.versionRows(t), "the check made no table")
	})

	t.Run("diverged: an edited migration is refused", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg, arbor.WithMigrations(history)))
		err := openAt(ctx, db, migratetest.SynthEdited())
		requireRefusal(t, err, domain.CodeSchemaDiverged, "version 2", "arbor admin migrate --plan")
		assert.Len(t, db.versionRows(t), 3)
	})

	t.Run("no history in the binary: no version question, any database opens", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg, arbor.WithMigrations(history)))
		require.NoError(t, openAt(ctx, db, nil), "versioned or not, the shape comparison is the whole check")
	})

	t.Run("the two checks: at the version, a database whose shape differs is drift, as before", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg, arbor.WithMigrations(history)))
		db.dropAgentColumn(t)
		err := openAt(ctx, db, history)
		de := requireRefusal(t, err, domain.CodeSchemaOutdated)
		var fields []string
		for _, d := range de.Details {
			fields = append(fields, d.Field)
		}
		assert.Contains(t, fields, "agent.last_session_step")
	})

	t.Run("the two checks: the version question comes first", func(t *testing.T) {
		db := fresh(t)
		require.NoError(t, arbor.Migrate(ctx, db.cfg, arbor.WithMigrations(history[:2])))
		db.dropAgentColumn(t)
		err := openAt(ctx, db, history)
		requireRefusal(t, err, domain.CodeSchemaBehind, "arbor admin migrate")
	})
}
