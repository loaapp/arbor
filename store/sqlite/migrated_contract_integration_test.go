//go:build integration

package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// The kernel contract suite against a database the migration runner made
// (docs/2026-12-29-design-migrations.md §4, proof 4: "the kernel contract
// suite run against it as setup"): the baseline, then a step of the proof's
// own, an expand with a Go data step, applied by the runner of `arbor admin
// migrate` beside the file; then the store opens it as a node's does. What
// the memory and the Postgres stores pass, a migrated file passes. Until
// wave M8 the kernel's own history is its baseline marker, so the step is a
// synthetic one beside it (a table no store creates, the shape check
// ignores).
func TestCoordinationStore_ContractOnAMigratedDatabase(t *testing.T) {
	coordtest.RunSkipping(t, func(t *testing.T) domain.CoordinationStore {
		path := filepath.Join(t.TempDir(), "arbor.db")
		beside, err := sqlite.OpenBeside(path)
		require.NoError(t, err)
		history := sqlite.Migrations()
		for i := range history { // the runner wants both drivers' text; this backend reads SQLite's
			history[i].SQL[domain.DriverPostgres] = history[i].SQL[domain.DriverSQLite]
		}
		step := `CREATE TABLE migfixture_note (id TEXT PRIMARY KEY, body TEXT NOT NULL); CREATE INDEX migfixture_note_body ON migfixture_note (body);`
		history = append(history, domain.Migration{Store: "kernel", Version: len(history) + 1, Name: "fixture_note", Kind: domain.MigrationExpand,
			SQL: map[string]string{domain.DriverSQLite: step, domain.DriverPostgres: step},
			Data: func(ctx context.Context, tx domain.MigrationTx) error {
				return tx.Exec(ctx, `INSERT INTO migfixture_note (id, body) VALUES ('n1', 'written by the data step')`)
			}})
		_, err = domain.NewMigrator(sqlite.NewMigrationBackend(beside.DB(), path), fixedClock{t: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)}, "proof", domain.MigrateOptions{}).Apply(context.Background(), history)
		require.NoError(t, err)
		require.NoError(t, beside.Close())

		s, err := sqlite.Open(path)
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close() })
		return s
	}, map[string]string{
		streamPrevGenerated: "the generated case runs in the store's own integration run on every seed; here it adds seconds and no migration question",
		inboxCapByPath:      "it holds an inbox at its cap of 1,000 rows: the store's own run covers it, and the migration changes no inbox",
	})
}
