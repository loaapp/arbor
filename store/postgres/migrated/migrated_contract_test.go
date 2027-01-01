//go:build integration

package migrated_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// The kernel contract suite against a database the migration runner made
// (docs/2026-12-29-design-migrations.md §4, proof 4), as arbor admin migrate
// makes one: the kernel's SQL as the baseline's bootstrap, the kernel's
// history, then a step of the proof's own (an expand with a Go data step, a
// table no store creates). Until wave M8 the kernel's own history is its
// baseline marker.
func TestCoordinationStore_ContractOnAMigratedDatabase(t *testing.T) {
	coordtest.Run(t, func(t *testing.T) domain.CoordinationStore {
		ctx := context.Background()
		pool := integtest.NewBlankPool(t, adminURL)
		history, err := domain.MergeMigrations(sqlite.Migrations(), postgres.Migrations())
		require.NoError(t, err)
		step := `CREATE TABLE migfixture_note (id TEXT PRIMARY KEY, body TEXT NOT NULL); CREATE INDEX migfixture_note_body ON migfixture_note (body);`
		history = append(history, domain.Migration{Store: "kernel", Version: len(history) + 1, Name: "fixture_note", Kind: domain.MigrationExpand,
			SQL: map[string]string{domain.DriverSQLite: step, domain.DriverPostgres: step},
			Data: func(ctx context.Context, tx domain.MigrationTx) error {
				return tx.Exec(ctx, `INSERT INTO migfixture_note (id, body) VALUES ('n1', 'written by the data step')`)
			}})
		_, err = domain.NewMigrator(postgres.NewMigrationBackend(pool), &tickClock{}, "proof", domain.MigrateOptions{
			Bootstrap: func(ctx context.Context) error { return postgres.Migrate(ctx, pool, "") },
		}).Apply(ctx, history)
		require.NoError(t, err)
		s, err := postgres.NewCoordinationStore(ctx, pool)
		require.NoError(t, err)
		return s
	})
}
