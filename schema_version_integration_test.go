//go:build integration

package arbor_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

func TestNodeVersionCheckPostgres(t *testing.T) {
	runNodeVersionScenarios(t, func(t *testing.T) versionDB {
		pool := integtest.NewPool(t, pgAdminURL)
		ctx := context.Background()
		return versionDB{
			exec: func(t *testing.T, q string) {
				_, err := pool.Exec(ctx, q)
				require.NoError(t, err)
			},
			cfg: pgCfg(dbURL(t, pool)),
			versionRows: func(t *testing.T) []domain.MigrationRow {
				rows, exists, err := postgres.NewMigrationBackend(pool).Rows(ctx)
				require.NoError(t, err)
				if !exists {
					return nil
				}
				return rows
			},
			dropAgentColumn: func(t *testing.T) {
				_, err := pool.Exec(ctx, `ALTER TABLE agent DROP COLUMN last_session_step`)
				require.NoError(t, err)
			},
		}
	})
}
