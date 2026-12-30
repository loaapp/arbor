package arbor

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Every store lists its migrations (docs/2026-12-29-design-migrations.md
// §10, wave M3), the root orders them, and schema.lock is what the owner
// approves.

// TestEveryStoreHasMigrations fails on a store that has tables and lists no
// migration, or lists one that is not a version 1 baseline, or whose two
// drivers disagree.
func TestEveryStoreHasMigrations(t *testing.T) {
	require.Empty(t, historyProblems(schemaStores()))
	stores := schemaStores()
	require.Len(t, stores, 11)
	ms := schemaMigrations()
	require.NoError(t, domain.ValidateMigrations(ms))
	byStore := map[string][]domain.Migration{}
	for _, m := range ms {
		byStore[m.Store] = append(byStore[m.Store], m)
	}
	for _, s := range stores {
		list := byStore[s.name]
		require.NotEmpty(t, list, "%s has tables and lists no migration", s.name)
		assert.Equal(t, domain.MigrationBaseline, list[0].Kind, s.name)
		assert.Equal(t, 1, list[0].Version, s.name)
		assert.Contains(t, list[0].SQL, domain.DriverSQLite, s.name)
		assert.Contains(t, list[0].SQL, domain.DriverPostgres, s.name)
	}
}

// The order of design §10: the secret plane first (a data step that seals
// needs the keys), then the kernel, then the planes and the modules in the
// order schemaStores lists them.
func TestMigrationsAreOrderedSecretsFirst(t *testing.T) {
	var order []string
	for _, m := range schemaMigrations() {
		if len(order) == 0 || order[len(order)-1] != m.Store {
			order = append(order, m.Store)
		}
	}
	assert.Equal(t, []string{"secrets", "kernel", "catalog", "directory", "artifacts", "coding", "connections", "memory", "outbound", "quality", "schedules"}, order)
}

func TestAStoreWithTablesAndNoMigrationsIsRefused(t *testing.T) {
	none := func() []domain.Migration { return nil }
	tables := func() string { return "CREATE TABLE IF NOT EXISTS t (id TEXT PRIMARY KEY);" }
	one := func() []domain.Migration { return schemaMigrations()[:1] }
	problems := historyProblems([]schemaStore{{name: "newstore", sqlite: tables, postgres: tables, sqliteMigrations: none, postgresMigrations: none}})
	require.NotEmpty(t, problems)
	assert.Contains(t, problems[0], "newstore")
	assert.Contains(t, problems[0], "no migration")

	// one driver lists and the other does not
	problems = historyProblems([]schemaStore{{name: "half", sqlite: tables, postgres: tables, sqliteMigrations: one, postgresMigrations: none}})
	require.NotEmpty(t, problems)
	assert.Contains(t, problems[0], "half")
}

func TestSchemaLockIsWhatTheStoresList(t *testing.T) {
	want := lockText(schemaMigrations())
	if os.Getenv("ARBOR_WRITE_LOCK") != "" {
		require.NoError(t, os.WriteFile("schema.lock", []byte(want), 0o644))
	}
	have, err := os.ReadFile("schema.lock")
	require.NoError(t, err, "schema.lock is committed at the repository root; ARBOR_WRITE_LOCK=1 go test -run TestSchemaLockIsWhatTheStoresList . writes it")
	assert.Empty(t, lockProblems(string(have), schemaMigrations()), "a migration was added, changed or removed without schema.lock: run ARBOR_WRITE_LOCK=1 go test -run TestSchemaLockIsWhatTheStoresList . and have the owner review the diff")
	assert.Equal(t, want, string(have))
}

func TestSchemaLockDisagreementsAreNamed(t *testing.T) {
	ms := schemaMigrations()
	require.NotEmpty(t, ms)
	lock := lockText(ms)
	require.Empty(t, lockProblems(lock, ms))
	lines := strings.Split(strings.TrimRight(lock, "\n"), "\n")

	t.Run("a checksum that differs", func(t *testing.T) {
		edited := strings.Replace(lock, ms[0].Checksum(), strings.Repeat("0", 64), 1)
		p := lockProblems(edited, ms)
		require.NotEmpty(t, p)
		assert.Contains(t, p[0], ms[0].Store)
		assert.Contains(t, p[0], "checksum")
	})
	t.Run("a migration the lock does not list", func(t *testing.T) {
		var kept []string
		for _, l := range lines {
			if !strings.Contains(l, ms[0].Checksum()) {
				kept = append(kept, l)
			}
		}
		p := lockProblems(strings.Join(kept, "\n")+"\n", ms)
		require.NotEmpty(t, p)
		assert.Contains(t, p[0], "not in schema.lock")
	})
	t.Run("a line for a migration no store lists", func(t *testing.T) {
		p := lockProblems(lock+"ghost 1 baseline baseline unreleased "+strings.Repeat("a", 64)+"\n", ms)
		require.NotEmpty(t, p)
		assert.Contains(t, p[0], "ghost")
	})
	t.Run("a release written over an unreleased migration", func(t *testing.T) {
		p := lockProblems(strings.Replace(lock, "unreleased", "v1.0.0", 1), ms)
		require.NotEmpty(t, p)
	})
}
