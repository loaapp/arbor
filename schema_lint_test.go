package arbor

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/recrypt/sqlplane"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/outbound"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/schedules"
)

// sealedTables is every table the recrypt walks (domain.SealedTable): the
// kernel's and each module's, the lists the node's recrypter is made of
// (recrypt.go: buildRecrypt). A module's list reads no field of the module.
func sealedTables() []domain.SealedTable {
	out := sqlplane.KernelTables()
	for _, m := range []domain.ModuleRecrypt{&artifacts.Module{}, &coding.Module{}, &memory.Module{}, &outbound.Module{}, &quality.Module{}, &schedules.Module{}} {
		out = append(out, m.RecryptTables()...)
	}
	return out
}

// lintConfig is what the linter reads of the repository: schema/large-
// tables.txt and the sealed columns.
func lintConfig(t testing.TB) migratetest.LintConfig {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("schema", "large-tables.txt"))
	require.NoError(t, err)
	large, err := migratetest.ParseLargeTables(string(text))
	require.NoError(t, err)
	sealed := map[string]map[string]bool{}
	for _, st := range sealedTables() {
		if sealed[st.Name] == nil {
			sealed[st.Name] = map[string]bool{}
		}
		for _, c := range st.Columns {
			sealed[st.Name][c.Name] = true
		}
	}
	return migratetest.LintConfig{Large: large, Sealed: sealed}
}

// Proof 3 of design §4 and §7's rule, over every migration of every store.
// Before the baselines are cut the lists hold markers, which the linter
// reads as nothing; the rules are proved on wrong migrations in
// domain/migratetest, and this is the day a migration is added.
func TestEveryMigrationPassesTheLinter(t *testing.T) {
	cfg := lintConfig(t)
	for _, m := range schemaMigrations() {
		for _, f := range migratetest.Lint(m, cfg) {
			t.Error(f.String())
		}
	}
}

// A name in schema/large-tables.txt or in a SealedTable that no store
// creates is a typo the linter would never find a statement for.
func TestTheLintersTablesAndColumnsAreOnesThatExist(t *testing.T) {
	ctx := context.Background()
	tables := map[string]map[string]string{}
	for _, s := range schemaStores() {
		db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "arbor.db"))
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, s.sqlite())
		require.NoError(t, err)
		shape, err := shapeOfSQLite(ctx, db)
		require.NoError(t, err)
		require.NoError(t, db.Close())
		for name, cols := range shape.Tables {
			tables[name] = cols
		}
	}
	cfg := lintConfig(t)
	for name := range cfg.Large {
		assert.Contains(t, tables, name, "schema/large-tables.txt names a table no store creates")
	}
	for name, cols := range cfg.Sealed {
		if !assert.Contains(t, tables, name, "a SealedTable names a table no store creates") {
			continue
		}
		for c := range cols {
			assert.Contains(t, tables[name], c, "table %s has no sealed column %s", name, c)
		}
	}
}

// unknownSealedTables are the tables a data step names as sealed that no
// SealedTable describes: a typo the step's declaration would hide, since the
// runner asks the key source for what the declaration says.
func unknownSealedTables(ms []domain.Migration) []string {
	known := map[string]bool{}
	for _, st := range sealedTables() {
		known[st.Name] = true
	}
	var out []string
	for _, m := range ms {
		if m.Backfill == nil {
			continue
		}
		for _, name := range m.Backfill.Sealed {
			if !known[name] {
				out = append(out, m.Store+"/"+m.Name+": "+name)
			}
		}
	}
	return out
}

// Every data step of every store names sealed tables the recrypt knows. No
// store has a data step before the baseline; the rule is proved on wrong ones.
func TestEveryDataStepNamesSealedTablesThatExist(t *testing.T) {
	assert.Empty(t, unknownSealedTables(schemaMigrations()))

	step := func(sealed ...string) domain.Migration {
		return domain.Migration{Store: "kernel", Name: "fill", Backfill: &domain.Backfill{Sealed: sealed}}
	}
	assert.Empty(t, unknownSealedTables([]domain.Migration{step("agent", "turn_step"), step()}))
	assert.Equal(t, []string{"kernel/fill: agnt"}, unknownSealedTables([]domain.Migration{step("agent", "agnt")}))
}
