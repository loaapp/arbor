package arbor

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// nodeSchemaCheck is what a running node asks of the database at each
// reflection tick (runtime.Deps.Schema, docs/2026-12-29-design-migrations.md
// §6): the version question of the node's open (domain.Migrator.Open), again.
// A database whose floor has risen above this binary's release answers
// conflict.schema_ahead, which drains the node; anything else it cannot
// read or does not like changes nothing here (a database that is behind or
// diverged now was not when the node opened it). nil for a node with no
// database of its own to ask (in process).
func nodeSchemaCheck(coord domain.CoordinationStore, ms []domain.Migration) func(context.Context) domain.NodeSchema {
	if ms == nil {
		ms = schemaMigrations()
	}
	if len(ms) == 0 {
		return nil
	}
	backend, database := versionBackend(coord)
	if backend == nil {
		return nil
	}
	release := domain.ReleasesOf(ms).Top()
	m := domain.NewMigrator(backend, SystemClock{}, "", domain.MigrateOptions{})
	return func(ctx context.Context) domain.NodeSchema {
		v, err := m.Open(ctx, ms, database)
		switch {
		case err == nil:
			return domain.NodeSchema{Release: release, Stores: v.Stores}
		case domain.HasCode(err, domain.CodeSchemaAhead):
			return domain.NodeSchema{Release: release, Err: err}
		default:
			return domain.NodeSchema{Release: release, Unread: err}
		}
	}
}
