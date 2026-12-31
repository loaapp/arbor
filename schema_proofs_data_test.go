package arbor_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// Proofs 4 and 6 of docs/2026-12-29-design-migrations.md §4: data and sealed
// data survive a migration. A node seeds a database (an app published, a
// session that took a turn and closed, a fork of it, another closed and
// archived), stops; the migration runner brings the database one version up
// by a migration of the proof's own (a table beside the stores', an index,
// and a Go data step that writes a row: the kinds of step a real one is);
// a node of the new history opens it, and the consistency checker, the
// ledger read back through the node's stores and, for the sealed fixture,
// every sealed value and the recrypt's status are what they were. Until
// wave M8 no store has a migration of its own, so the step is a synthetic
// one on the kernel's history; the proof is the same for the first real one.

const proofRoot = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="

var sealedValue = regexp.MustCompile(`enc1\.[a-z]\.[A-Za-z0-9%._~-]+\.[A-Za-z0-9_-]+`)

// proofDB is one database for a proof: how a node reaches it and how the
// rows are read raw, beside the node.
type proofDB struct {
	cfg arbor.Config
	// prepare makes what a node never makes (Postgres: the kernel's schema).
	prepare func(t testing.TB)
	// dump is every row of every table the stores own, as text, by table.
	dump func(t testing.TB) map[string][]string
}

// fixtureMigration is the step the proofs migrate by: version 2 of the
// kernel, an expand with a Go data step.
func fixtureMigration() domain.Migration {
	sql := `CREATE TABLE migfixture_note (id TEXT PRIMARY KEY, body TEXT NOT NULL);
CREATE INDEX migfixture_note_body ON migfixture_note (body);`
	return domain.Migration{Store: "kernel", Version: 2, Name: "fixture_note", Kind: domain.MigrationExpand,
		SQL: map[string]string{domain.DriverSQLite: sql, domain.DriverPostgres: sql},
		Data: func(ctx context.Context, tx domain.MigrationTx) error {
			return tx.Exec(ctx, `INSERT INTO migfixture_note (id, body) VALUES ('n1', 'written by the data step')`)
		}}
}

type fixtureWorld struct {
	ledgers map[string]string // a session's ledger read through the node, as JSON
	app     string
	status  string // the recrypt's status of the app's scope, as JSON; empty when the node seals nothing
}

func nodeOn(t *testing.T, st arbor.Stores, sealed bool) *arbortest.Node {
	t.Helper()
	opts := []arbor.Option{arbor.WithStores(st.Coord, st.Ephemeral, st.Artifacts, nil)}
	testOpts := []arbortest.Option{arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("the shop opens at nine") })}
	if sealed {
		opts = append(opts, arbor.WithEnvLookup(func(name string) (string, bool) {
			if name == "ROOT" {
				return proofRoot, true
			}
			return "", false
		}))
		testOpts = append(testOpts, arbortest.WithConfig(func(c *arbor.Config) { c.MasterKeyRef = "${ROOT}" }))
	}
	return arbortest.New(t, append(testOpts, arbortest.WithArborOptions(opts...))...)
}

// seed fills the database through a node and stops it.
func seed(t *testing.T, db proofDB, sealed bool) fixtureWorld {
	t.Helper()
	ctx := context.Background()
	st, err := arbor.OpenStoresWithMigrations(ctx, db.cfg, nil)
	require.NoError(t, err)
	n := nodeOn(t, st, sealed)
	app := n.PublishDir("examples/seed/03-labels")
	n.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	w := fixtureWorld{ledgers: map[string]string{}, app: app}

	first := n.OpenAs(cust, app, nil)
	front := n.Say(first.Session.ID, "front", "when do you open?", cust)
	n.WaitLedger(first.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	arbortest.CloseAndWait(t, n, first.Session.ID, cust)

	var at int64
	for _, e := range n.Ledger(first.Session.ID).Entries {
		if e.ForkPoint {
			at = e.Pos
		}
	}
	require.Positive(t, at)
	svc := n.Identity("ops", domain.AudienceService, domain.ScopeSessionsReadAll)
	fork, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, first.Session.ID, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at, Replay: true})
	require.NoError(t, err)
	n.WaitLedger(fork.Session.ID, func(r usecase.ReadLedgerResult) bool { return r.Session.Status == domain.SessionClosed })

	second := n.OpenAs(cust, app, nil)
	front2 := n.Say(second.Session.ID, "front", "and on sundays?", cust)
	n.WaitLedger(second.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front2)) > 0 })
	arbortest.CloseAndWait(t, n, second.Session.ID, cust)
	_, err = arbortest.ArchiveAs(n.Ctx, n.App, second.Session.ID)
	require.NoError(t, err)

	arbortest.SweepConsistency(t, n)
	for _, id := range []string{first.Session.ID, fork.Session.ID} {
		w.ledgers[id] = ledgerJSON(t, n, id)
	}
	w.status = recryptStatus(t, n, app, sealed)
	n.Stop()
	require.NoError(t, st.Close(ctx))
	return w
}

func ledgerJSON(t *testing.T, n *arbortest.Node, id string) string {
	t.Helper()
	b, err := json.Marshal(n.Ledger(id))
	require.NoError(t, err)
	return string(b)
}

func recryptStatus(t *testing.T, n *arbortest.Node, app string, sealed bool) string {
	t.Helper()
	if !sealed {
		return ""
	}
	s, err := n.App.Recrypt.Status(n.Ctx, domain.RecryptScope{App: app})
	require.NoError(t, err)
	b, err := json.Marshal(s)
	require.NoError(t, err)
	return string(b)
}

func sealedCount(rows map[string][]string) int {
	n := 0
	for _, rs := range rows {
		for _, r := range rs {
			n += len(sealedValue.FindAllString(r, -1))
		}
	}
	return n
}

// dataProblems is proofs 4 and 6 on one database, migrated by step: what is
// not as it was, in words; empty when the data survives. A table the step
// names in touches (a data step that rewrites rows says which) is not held to
// its bytes; every other is, and so is everything read through a node. A defect of the
// harness itself (a node that does not boot, a migration that does not run)
// fails t instead.
func dataProblems(t *testing.T, db proofDB, sealed bool, step domain.Migration, touches ...string) []string {
	t.Helper()
	ctx := context.Background()
	var out []string
	if db.prepare != nil {
		db.prepare(t)
	}
	w := seed(t, db, sealed)
	before := db.dump(t)
	require.NotEmpty(t, before["session"], "the fixture wrote sessions")
	if sealed {
		require.Positive(t, sealedCount(before), "the sealed fixture holds sealed values")
	} else {
		require.Zero(t, sealedCount(before), "the clear fixture holds none")
	}

	history := append(arbor.SchemaMigrations(), step)
	rep, err := arbor.MigrateReport(ctx, db.cfg, arbor.WithMigrations(history))
	require.NoError(t, err)
	require.Len(t, rep.Applied, 1, "the one migration the database lacked")

	after := db.dump(t)
	if got := firstRow(after["migfixture_note"]); !strings.Contains(got, "written by the data step") {
		out = append(out, "the data step did not run: "+got)
	}
	delete(after, "migfixture_note")
	for _, table := range sortedTables(before, after) {
		if slices.Contains(touches, table) {
			continue
		}
		if strings.Join(before[table], "\n") != strings.Join(after[table], "\n") {
			out = append(out, fmt.Sprintf("table %s: its rows changed (%d before, %d after): a migration changes no row of a store's, a sealed value or a digest in place", table, len(before[table]), len(after[table])))
		}
	}

	if len(out) > 0 {
		return out // rows that changed unasked are the finding; a node reading them would only add what it says of them
	}

	// a node of the new history opens it and reads what it held
	st, err := arbor.OpenStoresWithMigrations(ctx, db.cfg, history)
	require.NoError(t, err, "the database is at the version the new binary needs")
	defer func() { require.NoError(t, st.Close(ctx)) }()
	n := nodeOn(t, st, sealed)
	found := sweep(t, n)
	for _, f := range found {
		out = append(out, fmt.Sprintf("the consistency checker: %s %s of session %s: %s", f.Severity, f.What, f.Session, f.Detail))
	}
	for id, want := range w.ledgers {
		if got := ledgerJSON(t, n, id); got != want {
			out = append(out, fmt.Sprintf("session %s read through the node's stores is not what it was", id))
		}
	}
	if sealed {
		if got := recryptStatus(t, n, w.app, sealed); got != w.status {
			out = append(out, "recrypt status is not what it was:\n  "+w.status+"\n  "+got)
		}
	}
	return out
}

func sortedTables(a, b map[string][]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range []map[string][]string{a, b} {
		for k := range m {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}

// sweep is the consistency checker run to its end over a node's sessions,
// its findings returned, never failing the test: the proof says what it
// found.
func sweep(t *testing.T, n *arbortest.Node) []domain.CheckFinding {
	t.Helper()
	var found []domain.CheckFinding
	after := ""
	for i := 0; i < 1000; i++ {
		got, err := n.App.CheckConsistency.Do(n.Ctx, usecase.CheckCmd{After: after})
		require.NoError(t, err)
		found = append(found, got.Findings...)
		if got.Next == "" {
			return found
		}
		after = got.Next
	}
	require.Fail(t, "the sweep did not end")
	return nil
}

func firstRow(rows []string) string {
	if len(rows) == 0 {
		return ""
	}
	return rows[0]
}

// dumpSQLite is every row of every table of a SQLite file but the version
// tables, SQLite's own and the proof's.
func dumpSQLite(t testing.TB, path string) map[string][]string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer db.Close()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE 'arbor_migration%'`)
	require.NoError(t, err)
	var names []string
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		names = append(names, n)
	}
	require.NoError(t, rows.Close())
	out := map[string][]string{}
	for _, name := range names {
		out[name] = dumpTable(t, db, `SELECT * FROM "`+name+`"`)
	}
	return out
}

func dumpTable(t testing.TB, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.Query(query)
	require.NoError(t, err)
	defer rows.Close()
	cols, err := rows.Columns()
	require.NoError(t, err)
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		require.NoError(t, rows.Scan(ptrs...))
		parts := make([]string, len(vals))
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				v = string(b)
			}
			parts[i] = fmt.Sprintf("%s=%v", cols[i], v)
		}
		out = append(out, strings.Join(parts, "\x1f"))
	}
	require.NoError(t, rows.Err())
	sort.Strings(out)
	return out
}

func sqliteProofDB(t *testing.T) proofDB {
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")
	return proofDB{
		cfg:  arbor.Config{Store: "sqlite:" + path, Ephemeral: "memory", DataDir: dir},
		dump: func(t testing.TB) map[string][]string { return dumpSQLite(t, path) },
	}
}

func TestDataSurvivesAMigrationOnSQLite(t *testing.T) {
	assert.Empty(t, dataProblems(t, sqliteProofDB(t), false, fixtureMigration()))
}

func TestSealedDataSurvivesAMigrationOnSQLite(t *testing.T) {
	assert.Empty(t, dataProblems(t, sqliteProofDB(t), true, fixtureMigration()))
}

// The proofs are red on a migration that does what a migration must not
// (the brief's wrong ones, run for real): one that rewrites a sealed column,
// and one that renames the digest a blob is named by.
func TestAMigrationThatDamagesDataIsFound(t *testing.T) {
	damaging := func(sql string) domain.Migration {
		m := fixtureMigration()
		m.Name = "damage"
		m.Data = nil
		m.SQL = map[string]string{domain.DriverSQLite: sql, domain.DriverPostgres: sql}
		return m
	}
	t.Run("a sealed column rewritten in place (proof 6)", func(t *testing.T) {
		got := strings.Join(dataProblems(t, sqliteProofDB(t), true, damaging(
			`UPDATE session SET params = '{"tampered":true}'; CREATE TABLE migfixture_note (id TEXT PRIMARY KEY, body TEXT NOT NULL); INSERT INTO migfixture_note VALUES ('n1', 'written by the data step');`)), "\n")
		assert.Contains(t, got, "table session: its rows changed")
	})
	t.Run("a digest renamed, the table declared (proof 4: what a node reads of it)", func(t *testing.T) {
		got := strings.Join(dataProblems(t, sqliteProofDB(t), false, damaging(
			`UPDATE ledger_blob SET sha = 'x' || sha; CREATE TABLE migfixture_note (id TEXT PRIMARY KEY, body TEXT NOT NULL); INSERT INTO migfixture_note VALUES ('n1', 'written by the data step');`), "ledger_blob"), "\n")
		assert.NotContains(t, got, "its rows changed", "the step said it changes ledger_blob")
		assert.Contains(t, got, "read through the node's stores is not what it was")
	})
}
