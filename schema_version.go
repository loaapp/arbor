package arbor

import (
	"context"
	"log/slog"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// The node's version check (docs/2026-12-29-design-migrations.md §5): "is
// this database at my version?", answered from arbor_migration, before the
// shape comparison of schema_check.go and apart from it.
//
// How the two checks coexist, until the baseline (wave M8):
//
//   - A store is versioned when the binary lists a migration for it
//     (schemaMigrations). A binary that lists none (every binary until M3)
//     asks no version question at all: the shape comparison against a fresh
//     bootstrap is the whole check, as it was, with its codes
//     (schema_outdated, procedures_outdated).
//   - A binary that lists migrations asks the version question once, at the
//     kernel's open, for the whole database (it is one table for every
//     store): unversioned, behind, diverged and ahead past the floor refuse
//     with their own codes and never reach the shape comparison. Only a
//     database that passes (at the binary's version, or ahead within its
//     floor) goes on to the shape comparison, unchanged, which is the drift
//     check: a database at the right version whose shape differs is still
//     schema_outdated.
//   - The check reads and writes nothing of the version table's (it makes
//     none); only `arbor admin migrate` does.
//
// Not built here (wave M6): the comparison of an ahead database's shape as a
// subset of the live one. An ahead store is compared as every other, so a
// database an expand migration changed in a way this binary's shape
// comparison flags is refused (schema_outdated), never run on a wrong shape.

// checkVersions is nil when the database coord holds is at the history ms
// names (or ms is empty), and the refusal of design §5's table otherwise.
func checkVersions(ctx context.Context, coord domain.CoordinationStore, ms []domain.Migration) error {
	if len(ms) == 0 {
		return nil
	}
	var backend domain.MigrationBackend
	var database string
	switch c := storeBase(coord).(type) {
	case *sqlite.Store:
		backend, database = sqlite.NewMigrationBackend(c.DB(), c.Path()), c.Path()
		if c.Fresh() {
			// a file this open made: every migration is the head DDL's, so
			// each is recorded as applied, and the other stores' own create
			// (their constructors, right after) makes their tables
			if _, err := domain.NewMigrator(backend, SystemClock{}, buildVersion(func(string) string { return "" }).Version, domain.MigrateOptions{}).Record(ctx, ms); err != nil {
				return err
			}
		}
	case *postgres.CoordinationStore:
		backend, database = postgres.NewMigrationBackend(c.Pool()), c.Pool().Config().ConnConfig.Database
		if empty, err := postgresEmpty(ctx, c); err != nil {
			return err
		} else if empty {
			// a node never applies the kernel's schema on Postgres: the
			// database is made by the command, which also versions it
			return domain.SchemaBehind("kernel", 0, 1, false, "baseline")
		}
	default:
		return nil // in process: no database, no history
	}
	v, err := domain.NewMigrator(backend, SystemClock{}, "", domain.MigrateOptions{}).Open(ctx, ms, database)
	if err != nil {
		return err
	}
	for _, s := range v.Stores {
		if s.Ahead {
			slog.InfoContext(ctx, "database is ahead of this binary and within its floor",
				"store", s.Store, "found", s.Found, "wanted", s.Wanted, "floor", s.Floor)
		}
	}
	return nil
}

// postgresEmpty reports a database with no table in its schema: nothing has
// been migrated into it.
func postgresEmpty(ctx context.Context, c *postgres.CoordinationStore) (bool, error) {
	var n int
	if err := c.Pool().QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema()`).Scan(&n); err != nil {
		return false, domain.Unavailable("postgres: look for tables", err)
	}
	return n == 0, nil
}

// CheckStoreVersions is what the node does once it has opened the kernel's
// store: an empty SQLite file is versioned (every store's baseline
// recorded), and a database not at this binary's version is refused with
// the codes of docs/2026-12-29-design-migrations.md §5. A node opens its own
// stores and runs it; an embedder that hands a node stores it opened itself
// (WithStores) runs it on the coordination store it made.
func CheckStoreVersions(ctx context.Context, coord domain.CoordinationStore) error {
	return checkVersions(ctx, coord, schemaMigrations())
}
