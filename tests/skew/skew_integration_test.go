//go:build integration

// Package skew proves what a fleet in the middle of an upgrade depends on
// (docs/2026-12-29-design-migrations.md §6, wave M6): two Arbor nodes of
// adjacent schema releases on one Postgres database, and the migrate that
// moves the database from one to the other.
//
// No second schema release has shipped yet (the baseline, wave M8, is the
// first), so the "previous release" is a stand-in, not a binary built from a
// previous tag: a node of this tree opened with a shorter migration history,
// as a previous release's binary holds one. It is the same code the previous
// binary will run (the version question, the floor, the subset shape check,
// the node's registration, the drain), with the release and the history the
// only things that differ, and the histories are synthetic steps on the
// kernel's own table (`agent`), so the old node's inserts run against a
// table an expand migration really changed. From the second release on,
// this package gains a test that builds the previous tag's binary in a
// temporary directory and runs it beside the tree's.
package skew_test

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/usecase"
)

// The three releases of the kernel's synthetic history: v0.0.1 the baseline,
// v0.0.2 an expand that adds a nullable column to agent (the previous release
// keeps working: floor v0.0.1), v0.0.3 a contract that drops it again (floor
// v0.0.2: a v0.0.1 binary is refused from then on).
func history(releases int) []domain.Migration {
	all := kernelHistory()
	return all[:releases]
}

func kernelHistory() []domain.Migration {
	base := []domain.Migration{
		{Store: "kernel", Version: 1, Name: "baseline", Kind: domain.MigrationBaseline, Release: "v0.0.1",
			SQL: map[string]string{
				domain.DriverPostgres: `SELECT 1;`, domain.DriverSQLite: `SELECT 1;`, domain.DriverMemory: `SELECT 1;`,
			}},
		{Store: "kernel", Version: 2, Name: "add_skew_note", Kind: domain.MigrationExpand, Release: "v0.0.2", Floor: "v0.0.1",
			SQL: same(`ALTER TABLE agent ADD COLUMN skew_note TEXT;`)},
		{Store: "kernel", Version: 3, Name: "drop_skew_note", Kind: domain.MigrationContract, Release: "v0.0.3", Floor: "v0.0.2",
			SQL: same(`ALTER TABLE agent DROP COLUMN skew_note;`)},
	}
	return base
}

func same(sql string) map[string]string {
	return map[string]string{domain.DriverPostgres: sql, domain.DriverSQLite: sql, domain.DriverMemory: sql}
}

type database struct {
	pool *pgxpool.Pool
	cfg  arbor.Config
}

// newDatabase is a blank database on the embedded Postgres.
func newDatabase(t *testing.T) database {
	t.Helper()
	pool := integtest.NewBlankPool(t, pgAdminURL)
	u, err := url.Parse(pgAdminURL)
	require.NoError(t, err)
	u.Path = "/" + pool.Config().ConnConfig.Database
	return database{pool: pool, cfg: arbor.Config{Store: u.String(), Ephemeral: "memory", NodeID: "node-migrate"}}
}

func (d database) migrate(t *testing.T, ms []domain.Migration, opts ...arbor.MigrateOption) error {
	t.Helper()
	return arbor.Migrate(context.Background(), d.cfg, append([]arbor.MigrateOption{arbor.WithMigrations(ms)}, opts...)...)
}

func (d database) versions(t *testing.T) int {
	t.Helper()
	rows, _, err := postgres.NewMigrationBackend(d.pool).Rows(context.Background())
	require.NoError(t, err)
	return len(rows)
}

// register opens the stores of a node of the history ms: its connections
// name its release on the database, which is how `migrate` finds it.
func (d database) register(t *testing.T, nodeID string, ms []domain.Migration) arbor.Stores {
	t.Helper()
	cfg := d.cfg
	cfg.NodeID = nodeID
	st, err := arbor.OpenStoresWithMigrations(context.Background(), cfg, ms)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close(context.Background()) })
	return st
}

// node boots a whole node of the history ms on the database: the previous
// release's stand-in when ms is shorter than the database's.
func (d database) node(t *testing.T, nodeID string, ms []domain.Migration) (*arbortest.Node, *moduletest.Counter) {
	t.Helper()
	st := d.register(t, nodeID, ms)
	counter := moduletest.NewCounter()
	n := arbortest.New(t,
		arbortest.WithConfig(func(c *arbor.Config) { c.NodeID = nodeID }),
		arbortest.WithArborOptions(
			arbor.WithModule(counter),
			arbor.WithSchemaMigrations(ms),
			arbor.WithStores(st.Coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
		))
	return n, counter
}

func noNodes(context.Context) ([]domain.RegisteredNode, error) { return nil, nil }

// The previous release keeps working on a database an expand migration has
// changed: it opens it (the subset shape check), and its inserts, a session
// and its agents' rows and a turn's steps, run around the new column.
func TestTheOldNodesInsertsWorkAroundAnExpandedTable(t *testing.T) {
	db := newDatabase(t)
	require.NoError(t, db.migrate(t, history(2)))
	var col int
	require.NoError(t, db.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM information_schema.columns WHERE table_name = 'agent' AND column_name = 'skew_note'`).Scan(&col))
	require.Equal(t, 1, col, "the expand ran")

	old, counter := db.node(t, "node-old", history(1))
	app := arbortest.PublishCounting(t, old)
	ops := old.Identity("ops", domain.AudienceEmployee)
	sid := old.OpenAs(ops, app, nil).Session.ID
	tally := old.Say(sid, "tally", "count", ops)
	old.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) > 0 })
	old.WaitQuiet(sid)
	v, _ := counter.Value(sid)
	assert.Positive(t, v, "the turn ran: its steps were written")

	var nulls int
	require.NoError(t, db.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM agent WHERE session_id = $1 AND skew_note IS NULL`, sid).Scan(&nulls))
	assert.Positive(t, nulls, "the old node's agent rows were inserted, the new column left null")
}

// A contract step removes what the previous release uses, so it waits for
// the nodes: one of an older release than its floor, registered on the
// database, refuses it, naming the node; nothing is applied.
func TestAContractIsRefusedWhileAnOlderReleaseNodeIsRegistered(t *testing.T) {
	db := newDatabase(t)
	require.NoError(t, db.migrate(t, history(2)))
	db.register(t, "node-old", history(1))

	err := db.migrate(t, history(3), arbor.WithMigrateContract())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateNodesBehind), "%v", err)
	assert.Contains(t, err.Error(), "node-old")
	assert.Equal(t, 2, db.versions(t), "the contract step was not applied")

	// without the flag the step is only reported, and nothing is refused
	require.NoError(t, db.migrate(t, history(3)))
	assert.Equal(t, 2, db.versions(t))
	plan, err := arbor.MigratePlan(context.Background(), db.cfg, arbor.WithMigrations(history(3)))
	require.NoError(t, err)
	assert.True(t, plan.HasDeferred())
}

// With every registered node at the floor's release or newer, the contract
// step runs.
func TestAContractRunsWhenEveryRegisteredNodeIsAtItsFloor(t *testing.T) {
	db := newDatabase(t)
	require.NoError(t, db.migrate(t, history(2)))
	// a node of the next release, by the name its connections carry (the
	// stand-in cannot open a database at its own version: the synthetic
	// column is not in the kernel's bootstrap, which the strict shape check
	// of a database at the binary's version compares)
	cfg, err := pgx.ParseConfig(db.cfg.Store)
	require.NoError(t, err)
	cfg.RuntimeParams["application_name"] = "arbor/v0.0.2/node-new"
	conn, err := pgx.ConnectConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	require.NoError(t, db.migrate(t, history(3), arbor.WithMigrateContract()))
	assert.Equal(t, 3, db.versions(t))
}

// A node that is up when the floor rises above it (the contract ran with the
// nodes' check unable to see it: a node on another network, an operator's
// --contract after a restart the check raced) stops taking work: its health
// probe answers conflict.schema_ahead and its reflection says it is
// draining; it does not exit.
func TestAnOldNodeDrainsWhenTheFloorRises(t *testing.T) {
	db := newDatabase(t)
	require.NoError(t, db.migrate(t, history(2)))
	old, _ := db.node(t, "node-old", history(1))

	status := func() (int, string) {
		req, err := http.NewRequestWithContext(old.Ctx, http.MethodGet, old.URL()+"/healthz", nil)
		require.NoError(t, err)
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	old.ReflectNow()
	code, _ := status()
	assert.Equal(t, http.StatusOK, code, "within the floor")
	require.NoError(t, old.App.Node.Unready())

	require.NoError(t, db.migrate(t, history(3), arbor.WithMigrateContract(), arbor.WithMigrateNodes(noNodes)))
	assert.Equal(t, 3, db.versions(t))

	old.ReflectNow()
	code, body := status()
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, domain.CodeSchemaAhead)
	err := old.App.Node.Unready()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeSchemaAhead), "%v", err)
	require.NoError(t, old.Ctx.Err(), "the node still runs")
}

// Postgres crosses one release a run: a database at v0.0.1 with the
// migrations of v0.0.2 and v0.0.3 is refused, naming the release to run
// first, and --offline, for a database no node is on, lifts it.
func TestPostgresRefusesATwoReleaseJump(t *testing.T) {
	db := newDatabase(t)
	require.NoError(t, db.migrate(t, history(1)))

	err := db.migrate(t, history(3), arbor.WithMigrateContract())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateSkipsRelease), "%v", err)
	assert.Contains(t, err.Error(), "v0.0.2")
	assert.Equal(t, 1, db.versions(t), "nothing was applied")
	_, err = arbor.MigratePlan(context.Background(), db.cfg, arbor.WithMigrations(history(3)), arbor.WithMigrateContract())
	require.Error(t, err, "the plan refuses as the run does")
	assert.True(t, domain.HasCode(err, domain.CodeMigrateSkipsRelease), "%v", err)

	// the next release only, as a deploy does it
	require.NoError(t, db.migrate(t, history(3)))
	assert.Equal(t, 2, db.versions(t), "v0.0.2's expand; the contract is deferred")

	// a fleet stopped: both at once
	other := newDatabase(t)
	require.NoError(t, other.migrate(t, history(1)))
	require.NoError(t, other.migrate(t, history(3), arbor.WithMigrateContract(), arbor.WithMigrateOffline()))
	assert.Equal(t, 3, other.versions(t))
}

// --offline is for a stopped fleet: a node registered on the database
// refuses it.
func TestOfflineIsRefusedWhileANodeIsRegistered(t *testing.T) {
	db := newDatabase(t)
	require.NoError(t, db.migrate(t, history(1)))
	db.register(t, "node-old", history(1))
	err := db.migrate(t, history(3), arbor.WithMigrateContract(), arbor.WithMigrateOffline())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateNodesRunning), "%v", err)
	assert.Contains(t, err.Error(), "node-old")
	assert.Equal(t, 1, db.versions(t))
}
