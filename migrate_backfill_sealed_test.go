package arbor_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
)

// The sealed fixture's proof of a data step (docs/2026-12-29-design-
// migrations.md §4 proof 6 and §7, wave M7): a node seals a database, stops;
// `migrate` with the root key the node ran with runs a data step that opens
// every actor's sealed state through the key source, and writes it back
// sealed under the current key, each write naming the text it read. What the
// node reads afterwards is what it read, the digests and the keys are the
// bytes they were, the version of every sealed value is the one it had, and
// `recrypt status` says what it said. Without the key the step is refused and
// the database is as it was.

// resealStates is the step: each actor's state, opened, handed back as it is,
// sealed again. A value it finds it writes under the scope's current version
// of the key; the plaintext is the same, so nothing a node reads changes.
func resealStates(plain *int) domain.Migration {
	return domain.Migration{Store: "kernel", Version: 2, Name: "reseal_states", Kind: domain.MigrationData,
		SQL: map[string]string{domain.DriverSQLite: "-- reseal every actor's state\n", domain.DriverPostgres: "-- reseal every actor's state\n"},
		Backfill: &domain.Backfill{Sealed: []string{"agent"}, Step: func(ctx context.Context, b *domain.BackfillBatch) error {
			rs, err := b.Conn.Query(ctx, `SELECT CAST(id AS TEXT), CAST(state AS TEXT) FROM agent WHERE CAST(id AS TEXT) > ? ORDER BY id LIMIT ?`, b.Cursor, b.Budget)
			if err != nil {
				return err
			}
			type row struct{ id, state string }
			var got []row
			for rs.Next() {
				var r row
				if err := rs.Scan(&r.id, &r.state); err != nil {
					rs.Close()
					return err
				}
				got = append(got, r)
			}
			rs.Close()
			for _, r := range got {
				next, err := b.Rewrite(ctx, r.state, "kernel.state", func(p []byte) ([]byte, error) {
					*plain++
					if !json.Valid(p) {
						return nil, fmt.Errorf("the step was not given plaintext JSON: %q", p)
					}
					return p, nil
				})
				if err != nil {
					return err
				}
				if next != r.state {
					ok, err := b.Swap(ctx, "agent", map[string]any{"id": r.id}, "state", domain.ColumnText, r.state, next)
					if err != nil {
						return err
					}
					if ok {
						b.Changed++
					}
				}
				b.Next = r.id
			}
			b.Read, b.Done = len(got), len(got) < b.Budget
			return nil
		}},
	}
}

func sealedVersions(rows []string) []string {
	var out []string
	for _, r := range rows {
		for _, s := range sealedValue.FindAllString(r, -1) {
			sv, err := domain.ParseSealed(s)
			if err == nil {
				out = append(out, fmt.Sprintf("%s v%d", sv.Scope, sv.Version))
			}
		}
	}
	slices.Sort(out)
	return out
}

func TestASealedDataStepKeepsDigestsKeysAndRecryptStatusOnSQLite(t *testing.T) {
	sealedStepHolds(t, sqliteProofDB(t))
}

// sealedStepHolds is the proof on one database (Postgres's half is
// schema_proofs_data_integration_test.go).
func sealedStepHolds(t *testing.T, db proofDB) {
	t.Helper()
	ctx := context.Background()
	if db.prepare != nil {
		db.prepare(t)
	}
	w := seed(t, db, true)
	before := db.dump(t)
	require.Positive(t, sealedCount(before))

	cfg := db.cfg
	cfg.MasterKeyRef = "${ROOT}"
	env := arbor.WithMigrateEnv(func(name string) (string, bool) {
		if name == "ROOT" {
			return proofRoot, true
		}
		return "", false
	})
	plain := 0
	history := append(arbor.SchemaMigrations(), resealStates(&plain))

	// no root key: refused, naming the step and the flag, and the file is as it was
	noKey := db.cfg
	_, err := arbor.MigrateReport(ctx, noKey, arbor.WithMigrations(history))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateNeedsKeys), "%v", err)
	assert.Contains(t, err.Error(), "reseal_states")
	assert.Zero(t, plain, "the step did not run")
	assert.Equal(t, before["agent"], db.dump(t)["agent"])

	rep, err := arbor.MigrateReport(ctx, cfg, arbor.WithMigrations(history), env, arbor.WithMigrateBatch(2, 0))
	require.NoError(t, err)
	require.Len(t, rep.Applied, 1)
	require.Positive(t, plain, "the step was given plaintext through the key source")

	after := db.dump(t)
	var problems []string
	for _, table := range sortedTables(before, after) {
		if table == "agent" {
			continue
		}
		if strings.Join(before[table], "\n") != strings.Join(after[table], "\n") {
			problems = append(problems, fmt.Sprintf("table %s: its rows changed", table))
		}
	}
	assert.Empty(t, problems, "every row of every table but the step's is the bytes it was: the ledger's digests (ledger_blob), the keys and the node records (secret_record), the job record gone")
	assert.NotEqual(t, before["agent"], after["agent"], "the step wrote: each value was sealed anew")
	assert.Equal(t, sealedVersions(before["agent"]), sealedVersions(after["agent"]), "under the version each had: a migration changes no key")
	assert.Equal(t, sealedCount(map[string][]string{"agent": before["agent"]}), sealedCount(map[string][]string{"agent": after["agent"]}))

	// a node of the new history reads what it read
	st, err := arbor.OpenStoresWithMigrations(ctx, cfg, history)
	require.NoError(t, err)
	defer func() { require.NoError(t, st.Close(ctx)) }()
	n := nodeOn(t, st, true)
	for _, f := range sweep(t, n) {
		t.Errorf("the consistency checker: %s %s of session %s: %s", f.Severity, f.What, f.Session, f.Detail)
	}
	for id, want := range w.ledgers {
		assert.Equal(t, want, ledgerJSON(t, n, id), "session %s read through the node's stores", id)
	}
	assert.Equal(t, w.status, recryptStatus(t, n, w.app, true), "recrypt status is what it was")
}

// The same step on a database that seals nothing is given the clear column,
// needs no key, and writes nothing (a value that is its own rewrite is left).
func TestADataStepOnAClearDatabaseNeedsNoKeysOnSQLite(t *testing.T) {
	clearStepHolds(t, sqliteProofDB(t))
}

func clearStepHolds(t *testing.T, db proofDB) {
	t.Helper()
	ctx := context.Background()
	if db.prepare != nil {
		db.prepare(t)
	}
	w := seed(t, db, false)
	before := db.dump(t)
	plain := 0
	history := append(arbor.SchemaMigrations(), resealStates(&plain))
	rep, err := arbor.MigrateReport(ctx, db.cfg, arbor.WithMigrations(history))
	require.NoError(t, err)
	require.Len(t, rep.Applied, 1)
	assert.Positive(t, plain, "the step was given the column's text")
	assert.Equal(t, before, db.dump(t))
	_ = w
}
