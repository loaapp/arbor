//go:build integration

package arbor_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// Postgres's half of the proofs of design §4 (schema_proofs_unit_test.go is
// SQLite's): each version's database is made on a database of its own on the
// embedded server, and its shape read from the catalogs as the schema check
// reads them.
type pgBuilder struct{}

func (pgBuilder) Driver() string { return domain.DriverPostgres }

func (pgBuilder) ShapeAt(t testing.TB, h arbor.ProofHistory, n int) migratetest.Shape {
	t.Helper()
	ctx := context.Background()
	pool := integtest.NewBlankPool(t, pgAdminURL)
	if !h.Cut() {
		_, err := pool.Exec(ctx, h.Head)
		require.NoError(t, err)
	}
	m := domain.NewMigrator(postgres.NewMigrationBackend(pool), arbor.ProofClock(), "proof", domain.MigrateOptions{})
	_, err := m.Apply(ctx, h.Migrations[:n])
	require.NoError(t, err)
	s, err := arbor.ShapeOfPostgres(ctx, pool)
	require.NoError(t, err)
	return s
}

func (pgBuilder) Bootstrap(t testing.TB, h arbor.ProofHistory) migratetest.Shape {
	t.Helper()
	ctx := context.Background()
	pool := integtest.NewBlankPool(t, pgAdminURL)
	_, err := pool.Exec(ctx, h.Head)
	require.NoError(t, err)
	s, err := arbor.ShapeOfPostgres(ctx, pool)
	require.NoError(t, err)
	return s
}

func TestMigrationsEqualBootstrapPostgres(t *testing.T) {
	golden := arbor.ReadShapes(t)
	write := arbor.ShapeWriter(t)
	for _, h := range arbor.RealHistories(domain.DriverPostgres) {
		t.Run(h.Store, func(t *testing.T) {
			assert.Empty(t, arbor.ProveHistory(t, pgBuilder{}, h, golden, write))
		})
	}
}

func TestMigrationsEqualBootstrapOnTheSyntheticHistoryPostgres(t *testing.T) {
	b := pgBuilder{}
	dir := map[string][]byte{}
	write := func(name string, doc []byte) { dir[name] = doc }
	h := arbor.SynthHistory(domain.DriverPostgres, migratetest.Synth())
	require.Empty(t, arbor.ProveHistory(t, b, h, dir, write))
	require.Len(t, dir, 3)
	assert.Empty(t, arbor.ProveHistory(t, b, h, dir, nil))

	join := func(ps []string) string { return joinLines(ps) }
	assert.Contains(t, join(arbor.ProveHistory(t, b, arbor.SynthHistory(domain.DriverPostgres, migratetest.Synth()[:2]), nil, nil)), "synth_item_note_idx",
		"an index forgotten: the head has it and no migration makes it")
	assert.Contains(t, join(arbor.ProveHistory(t, b, arbor.SynthHistory(domain.DriverPostgres, migratetest.Synth()[:1]), nil, nil)), "synth_item.note",
		"a column forgotten")
	assert.Contains(t, join(arbor.ProveHistory(t, b, h, map[string][]byte{}, nil)), "ARBOR_WRITE_SHAPES")
}

func joinLines(ps []string) string {
	s := ""
	for _, p := range ps {
		s += p + "\n"
	}
	return s
}
