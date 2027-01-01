//go:build integration

package arbor_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// `arbor admin migrate` on Postgres over the runner: the kernel's SQL as the
// bootstrap, then the synthetic history; a node opens the migrated database
// (the version table is no store's, so the schema check does not see it).
func TestMigratePostgresAppliesTheHistoryAndTheNodeOpensIt(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx := context.Background()
	cfg := pgCfg(dbURL(t, pool))

	plan, err := arbor.MigratePlan(ctx, cfg, arbor.WithMigrations(migratetest.Synth()))
	require.NoError(t, err)
	assert.Len(t, plan.Stores[0].Steps, 3)
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_name = 'arbor_migration'`).Scan(&n))
	assert.Zero(t, n, "a plan makes no table")

	require.NoError(t, arbor.Migrate(ctx, cfg, arbor.WithMigrations(migratetest.Synth())))
	rows, _, err := postgres.NewMigrationBackend(pool).Rows(ctx)
	require.NoError(t, err)
	assert.Len(t, rows, 3)

	st, err := openNodeAt(ctx, cfg, migratetest.Synth())
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))

	require.NoError(t, arbor.Migrate(ctx, cfg, arbor.WithMigrations(migratetest.Synth())), "again")
	plan, err = arbor.MigratePlan(ctx, cfg, arbor.WithMigrations(migratetest.Synth()))
	require.NoError(t, err)
	assert.True(t, plan.Empty())
}

// A migrate refused by another migrator's lock runs none of the bootstrap.
func TestMigratePostgresIsRefusedWhileAnotherMigratorHoldsTheLock(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx := context.Background()
	release, err := postgres.NewMigrationBackend(integtest.NewSiblingPool(t, pool)).Lock(ctx)
	require.NoError(t, err)
	defer release()

	err = arbor.Migrate(ctx, pgCfg(dbURL(t, pool)), arbor.WithMigrations(migratetest.Synth()))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateRunning), "%v", err)
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_name IN ('arbor_migration', 'synth_item')`).Scan(&n))
	assert.Zero(t, n)
}

// A data step killed in the middle of a batch, on Postgres: resumed at the
// cursor kept in the secret plane, ending with every row as an unkilled run
// leaves it (migrate_backfill_test.go has the SQLite run).
func TestABackfillKilledMidBatchResumesOnPostgres(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx := context.Background()
	cfg := pgCfg(dbURL(t, pool))
	kill, seen := 2, 0
	step := func() []domain.Migration { return migratetest.ItemsHistory(migratetest.UpperStep(&kill, &seen)) }

	_, err := arbor.MigrateReport(ctx, cfg, arbor.WithMigrations(step()), arbor.WithMigrateBatch(3, 0))
	require.ErrorContains(t, err, "killed mid-batch")
	var jobs int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM secret_record WHERE name LIKE 'migrate-job.%'`).Scan(&jobs))
	assert.Equal(t, 1, jobs, "the job is kept in the secret plane")
	rows, _, err := postgres.NewMigrationBackend(pool).Rows(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.False(t, rows[1].Applied())

	_, err = arbor.MigrateCheck(ctx, cfg, arbor.WithMigrations(step()))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeSchemaBehind), "%v", err)

	rep, err := arbor.MigrateReport(ctx, cfg, arbor.WithMigrations(step()), arbor.WithMigrateBatch(3, 0))
	require.NoError(t, err)
	assert.Len(t, rep.Applied, 1)
	rs, err := pool.Query(ctx, `SELECT body FROM bf_item ORDER BY id`)
	require.NoError(t, err)
	var got []string
	for rs.Next() {
		var b string
		require.NoError(t, rs.Scan(&b))
		got = append(got, b)
	}
	rs.Close()
	require.Len(t, got, migratetest.Items)
	for i, b := range got {
		assert.Equal(t, fmt.Sprintf("BODY %d", i+1), b)
	}
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM secret_record WHERE name LIKE 'migrate-job.%'`).Scan(&jobs))
	assert.Zero(t, jobs)
}
