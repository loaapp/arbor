//go:build integration

package migrated_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/store/integtest"
)

// adminURL points at a maintenance database on this package's own test
// server; each test's database is created from it.
var adminURL string

// TestMain boots one Postgres for the package (integtest.StartPostgres: the
// server named by ARBOR_TEST_POSTGRES_URL, or an embedded Postgres 17 of
// its own, on a port and under a runtime directory of its own).
func TestMain(m *testing.M) {
	integtest.RunWithPostgres(m, func(url string) { adminURL = url })
}

// newPool creates a fresh database, migrates it from the embedded SQL, and
// drops it when the test ends.
func newPool(t *testing.T) *pgxpool.Pool { return integtest.NewPool(t, adminURL) }
