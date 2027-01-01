package migratetest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func migratorWith(b domain.MigrationBackend, opts domain.MigrateOptions) *domain.Migrator {
	return domain.NewMigrator(b, newStepClock(), "test-binary", opts)
}

func nodes(ns ...domain.RegisteredNode) domain.NodeSource {
	return func(context.Context) ([]domain.RegisteredNode, error) { return ns, nil }
}

// runSkew is the suite's half for the fleet rules of wave M6: kinds and
// floors, adjacency, the contract gate and the archive write version.
func runSkew(t *testing.T, h Harness) {
	ctx := context.Background()

	t.Run("a contract step is left for --contract and the new binary runs without it", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migrator(b).Apply(ctx, SynthFleet()[:2])
		require.NoError(t, err)

		rep, err := migrator(b).Apply(ctx, SynthFleet())
		require.NoError(t, err)
		assert.Empty(t, rep.Applied, "the contract is not applied unasked")
		require.Len(t, rep.Deferred, 1)
		assert.Equal(t, domain.MigrationContract, rep.Deferred[0].Kind)
		assert.True(t, db.HasColumn(t, "synth_item", "note"), "what the contract removes is still there")

		p, err := migrator(b).Plan(ctx, SynthFleet())
		require.NoError(t, err)
		assert.True(t, p.Empty())
		assert.True(t, p.HasDeferred())
		assert.Contains(t, p.Text(), "deferred 3 drop_note (contract)")
		require.NoError(t, migrator(b).Check(ctx, SynthFleet()), "a database with only a contract step to come is at the binary's version")

		v, err := migrator(b).Open(ctx, SynthFleet(), "db")
		require.NoError(t, err, "the binary of the release does not use what its contract removes")
		assert.True(t, v.Stores[0].ContractPending)
		assert.Equal(t, 2, v.Stores[0].Found)
	})

	t.Run("a step behind a contract step is behind, not pending", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migrator(b).Apply(ctx, SynthFleet()[:1])
		require.NoError(t, err)
		_, err = migrator(b).Open(ctx, SynthFleet(), "db")
		assert.True(t, domain.HasCode(err, domain.CodeSchemaBehind), "an expand is missing too: %v", err)
	})

	t.Run("a contract step is refused while a node of the older release is registered", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migrator(b).Apply(ctx, SynthFleet()[:2])
		require.NoError(t, err)

		old := domain.RegisteredNode{ID: "node-a", Release: "v0.0.1", Source: "fleet"}
		fine := domain.RegisteredNode{ID: "node-b", Release: "v0.0.2", Source: "fleet"}
		_, err = migratorWith(b, domain.MigrateOptions{AllowContract: true, Nodes: nodes(fine, old)}).Apply(ctx, SynthFleet())
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeMigrateNodesBehind), "%v", err)
		assert.Contains(t, err.Error(), "node-a")
		assert.NotContains(t, err.Error(), "node-b")
		assert.True(t, db.HasColumn(t, "synth_item", "note"), "nothing was applied")
		assert.Len(t, rowsOf(t, b), 2)

		_, err = migratorWith(b, domain.MigrateOptions{AllowContract: true, Nodes: nodes(domain.RegisteredNode{ID: "node-c"})}).Apply(ctx, SynthFleet())
		assert.True(t, domain.HasCode(err, domain.CodeMigrateNodesBehind), "a node that reports no release is behind: %v", err)

		_, err = migratorWith(b, domain.MigrateOptions{AllowContract: true, Nodes: func(context.Context) ([]domain.RegisteredNode, error) {
			return nil, domain.Unavailable("redis", nil)
		}}).Apply(ctx, SynthFleet())
		require.Error(t, err, "a fleet that cannot be listed is not one that is empty")
		assert.Contains(t, err.Error(), "could not be listed")

		rep, err := migratorWith(b, domain.MigrateOptions{AllowContract: true, Nodes: nodes(fine)}).Apply(ctx, SynthFleet())
		require.NoError(t, err)
		require.Len(t, rep.Applied, 1)
		assert.False(t, db.HasColumn(t, "synth_item", "note"))
	})

	t.Run("a contract step of a release a node is on is refused by the node's own open", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migratorWith(b, domain.MigrateOptions{AllowContract: true}).Apply(ctx, SynthFleet())
		require.NoError(t, err)
		// a binary of v0.0.1 (the baseline alone) is below the floor v0.0.2
		_, err = migrator(b).Open(ctx, SynthFleet()[:1], "db")
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeSchemaAhead), "%v", err)
		assert.Contains(t, err.Error(), "v0.0.2")
		// a binary of v0.0.2 is not
		v, err := migrator(b).Open(ctx, SynthFleet()[:2], "db")
		require.NoError(t, err)
		assert.True(t, v.Stores[0].Ahead)
	})

	t.Run("a migrate that would skip a release is refused; the chain and --offline allow it", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migrator(b).Apply(ctx, SynthFleet()[:1])
		require.NoError(t, err)

		_, err = migratorWith(b, domain.MigrateOptions{AllowContract: true}).Apply(ctx, SynthFleet())
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeMigrateSkipsRelease), "%v", err)
		assert.Contains(t, err.Error(), "v0.0.2")
		assert.Len(t, rowsOf(t, b), 1, "nothing was applied")
		_, err = migratorWith(b, domain.MigrateOptions{AllowContract: true}).Plan(ctx, SynthFleet())
		assert.True(t, domain.HasCode(err, domain.CodeMigrateSkipsRelease), "the plan refuses what the run refuses: %v", err)
		// without the contract flag the run is the next release's alone: the contract is deferred, and no release is skipped
		p, err := migrator(b).Plan(ctx, SynthFleet())
		require.NoError(t, err)
		assert.True(t, p.HasDeferred())

		// one release at a time is the Postgres way
		_, err = migrator(b).Apply(ctx, SynthFleet()[:2])
		require.NoError(t, err)
		rep, err := migratorWith(b, domain.MigrateOptions{AllowContract: true}).Apply(ctx, SynthFleet())
		require.NoError(t, err)
		require.Len(t, rep.Applied, 1)

		// SQLite's way: every release in one run
		db2 := h.New(t)
		b2 := db2.Backend(t)
		_, err = migrator(b2).Apply(ctx, SynthFleet()[:1])
		require.NoError(t, err)
		rep, err = migratorWith(b2, domain.MigrateOptions{Chain: true, AllowContract: true}).Apply(ctx, SynthFleet())
		require.NoError(t, err)
		require.Len(t, rep.Applied, 2, "the expand and the contract")
		assert.False(t, db2.HasColumn(t, "synth_item", "note"))
	})

	t.Run("an empty database is any release's to begin", func(t *testing.T) {
		db := h.New(t)
		rep, err := migratorWith(db.Backend(t), domain.MigrateOptions{AllowContract: true}).Apply(ctx, SynthFleet())
		require.NoError(t, err)
		assert.Len(t, rep.Applied, 3)
	})

	t.Run("--offline is refused while a node is registered and chains when none is", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migrator(b).Apply(ctx, SynthFleet()[:1])
		require.NoError(t, err)
		_, err = migratorWith(b, domain.MigrateOptions{Offline: true, AllowContract: true, Nodes: nodes(domain.RegisteredNode{ID: "node-a", Release: "v0.0.1"})}).Apply(ctx, SynthFleet())
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeMigrateNodesRunning), "%v", err)
		assert.Len(t, rowsOf(t, b), 1)

		rep, err := migratorWith(b, domain.MigrateOptions{Offline: true, AllowContract: true, Nodes: nodes()}).Apply(ctx, SynthFleet())
		require.NoError(t, err)
		assert.Len(t, rep.Applied, 2)
	})

	t.Run("the archive write version is the newest applied migration's, and a node writes no more than it", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		v, err := migrator(b).ArchiveWriteVersion(ctx, 25)
		require.NoError(t, err)
		assert.Equal(t, 25, v, "no migration says: a node writes its own")

		_, err = migrator(b).Apply(ctx, SynthArchive()[:2])
		require.NoError(t, err)
		v, err = migrator(b).ArchiveWriteVersion(ctx, 25)
		require.NoError(t, err)
		assert.Equal(t, 24, v, "the release that bumps the format keeps writing the previous one")
		v, err = migrator(b).ArchiveWriteVersion(ctx, 24)
		require.NoError(t, err)
		assert.Equal(t, 24, v)

		_, err = migratorWith(b, domain.MigrateOptions{AllowContract: true}).Apply(ctx, SynthArchive())
		require.NoError(t, err)
		v, err = migrator(b).ArchiveWriteVersion(ctx, 25)
		require.NoError(t, err)
		assert.Equal(t, 25, v, "the next release's step raises it")
		v, err = migrator(b).ArchiveWriteVersion(ctx, 24)
		require.NoError(t, err)
		assert.Equal(t, 24, v, "an older binary writes what it can")
	})
}
