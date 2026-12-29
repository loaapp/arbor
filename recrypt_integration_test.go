//go:build integration

package arbor_test

import (
	"testing"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
)

// The recrypt on PostgreSQL: the same two scenarios as on SQLite, over the
// pool (jsonb columns written back through a cast), the node's own kernel
// rows and the secret plane's job record in one database.
func recryptOnPostgres(t *testing.T) *recryptWorld {
	t.Helper()
	coord := integtest.NewCoordinationStore(t, pgAdminURL)
	return newRecryptWorld(t, arbortest.WithArborOptions(arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
}

func TestARecryptMovesAScopeOffItsOldKeyVersionOnPostgres(t *testing.T) {
	recryptRotateScenario(t, recryptOnPostgres(t))
}

func TestAReplacedDigestKeyLeavesNothingNamingTheOldRefsOnPostgres(t *testing.T) {
	recryptReplaceScenario(t, recryptOnPostgres(t))
}

// The cost of a recrypt on PostgreSQL: one closed session of a thousand
// steps and its blobs, rotated, then rotated again with a replaced digest
// key (the figures are logged: go test -tags integration -v -run Cost).
func TestRecryptCostOnPostgres(t *testing.T) {
	coord := integtest.NewCoordinationStore(t, pgAdminURL)
	w, steps := recryptCostWorld(t, 1000, 100, arbortest.WithArborOptions(arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
	t.Logf("a session of %d steps", steps)
	w.timed(t, "rotate", domain.RecryptCmd{Partition: "ashfall", Rotate: true})
	w.timed(t, "rotate + replace digest", domain.RecryptCmd{Partition: "ashfall", Rotate: true, ReplaceDigestKey: true})
	w.check(t)
}
