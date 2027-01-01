//go:build integration

package arbor_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/store/integtest"
)

// Postgres's half of proofs 4 and 6 (schema_proofs_data_test.go has the
// SQLite half and the proofs themselves): the same fixture, the same
// migration, on a database `arbor admin migrate` made, a node opening it.

func dumpPostgres(t testing.TB, pool *pgxpool.Pool) map[string][]string {
	t.Helper()
	ctx := context.Background()
	rows, err := pool.Query(ctx, `SELECT table_name FROM information_schema.tables
 WHERE table_schema = current_schema() AND table_type = 'BASE TABLE' AND table_name NOT LIKE 'arbor_migration%'`)
	require.NoError(t, err)
	var names []string
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		names = append(names, n)
	}
	rows.Close()
	out := map[string][]string{}
	for _, name := range names {
		rs, err := pool.Query(ctx, `SELECT row_to_json(t)::text FROM "`+name+`" t ORDER BY 1`)
		require.NoError(t, err)
		list := []string{}
		for rs.Next() {
			var r string
			require.NoError(t, rs.Scan(&r))
			list = append(list, r)
		}
		require.NoError(t, rs.Err())
		out[name] = list
	}
	return out
}

func postgresProofDB(t *testing.T) proofDB {
	pool := integtest.NewBlankPool(t, pgAdminURL)
	cfg := pgCfg(dbURL(t, pool))
	cfg.ArtifactDir = t.TempDir()
	return proofDB{
		cfg:     cfg,
		prepare: func(t testing.TB) { require.NoError(t, arbor.Migrate(context.Background(), cfg)) },
		dump:    func(t testing.TB) map[string][]string { return dumpPostgres(t, pool) },
	}
}

func TestDataSurvivesAMigrationOnPostgres(t *testing.T) {
	assert.Empty(t, dataProblems(t, postgresProofDB(t), false, fixtureMigration()))
}

func TestSealedDataSurvivesAMigrationOnPostgres(t *testing.T) {
	assert.Empty(t, dataProblems(t, postgresProofDB(t), true, fixtureMigration()))
}

// The data step of M7 (migrate_backfill_sealed_test.go) on a Postgres database
// a node sealed: the same proof, the same step, Postgres's casts and numbering.
func TestASealedDataStepKeepsDigestsKeysAndRecryptStatusOnPostgres(t *testing.T) {
	sealedStepHolds(t, postgresProofDB(t))
}

func TestADataStepOnAClearDatabaseNeedsNoKeysOnPostgres(t *testing.T) {
	clearStepHolds(t, postgresProofDB(t))
}
