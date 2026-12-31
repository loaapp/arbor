package arbor

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/store/sqlite"
)

// sqliteBuilder makes SQLite databases in files under the test's directory.
type sqliteBuilder struct{}

func (sqliteBuilder) Driver() string { return domain.DriverSQLite }

func (sqliteBuilder) ShapeAt(t testing.TB, h ProofHistory, n int) migratetest.Shape {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "arbor.db")
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer db.Close()
	if !h.Cut() {
		_, err = db.ExecContext(ctx, h.Head)
		require.NoError(t, err)
	}
	m := domain.NewMigrator(sqlite.NewMigrationBackend(db, path), proofClock{}, "proof", domain.MigrateOptions{})
	_, err = m.Apply(ctx, h.Migrations[:n])
	require.NoError(t, err)
	s, err := shapeOfSQLite(ctx, db)
	require.NoError(t, err)
	return s
}

func (sqliteBuilder) Bootstrap(t testing.TB, h ProofHistory) migratetest.Shape {
	t.Helper()
	ctx := context.Background()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = db.ExecContext(ctx, h.Head)
	require.NoError(t, err)
	s, err := shapeOfSQLite(ctx, db)
	require.NoError(t, err)
	return s
}

func synthHistory(ms []domain.Migration) ProofHistory {
	return ProofHistory{Store: migratetest.SynthStore, Driver: domain.DriverSQLite, Head: migratetest.SynthHead(), Migrations: ms}
}

func joined(ps []string) string {
	s := ""
	for _, p := range ps {
		s += p + "\n"
	}
	return s
}

// The proofs of design §4, on the synthetic history (the real stores list
// only a baseline marker before wave M8): each is red on the deliberately
// wrong migration the brief names.
func TestMigrationsEqualBootstrapOnTheSyntheticHistory(t *testing.T) {
	b := sqliteBuilder{}
	dir := map[string][]byte{}
	write := func(name string, doc []byte) { dir[name] = doc }

	// right: the golden shapes are written, then hold
	h := synthHistory(migratetest.Synth())
	require.Empty(t, ProveHistory(t, b, h, dir, write))
	require.Len(t, dir, 3, "a golden shape for each of the three versions")
	assert.Empty(t, ProveHistory(t, b, h, dir, nil), "and the history is proven against them")

	t.Run("an index forgotten: the head has it and no migration makes it", func(t *testing.T) {
		got := joined(ProveHistory(t, b, synthHistory(migratetest.Synth()[:2]), nil, nil))
		assert.Contains(t, got, "synth_item_note_idx")
	})
	t.Run("a column forgotten: the head has it and no migration adds it", func(t *testing.T) {
		got := joined(ProveHistory(t, b, synthHistory(migratetest.Synth()[:1]), nil, nil))
		assert.Contains(t, got, "synth_item.note")
	})
	t.Run("a migration the head does not hold", func(t *testing.T) {
		wrong := synthHistory(migratetest.Synth())
		wrong.Head = `CREATE TABLE synth_item (id TEXT PRIMARY KEY, body TEXT NOT NULL, note TEXT);`
		got := joined(ProveHistory(t, b, wrong, nil, nil))
		assert.Contains(t, got, "synth_item_note_idx")
	})
	t.Run("a golden shape that does not hold", func(t *testing.T) {
		tampered := map[string][]byte{}
		for k, v := range dir {
			tampered[k] = v
		}
		name := migratetest.ShapeFileName(migratetest.SynthStore, domain.DriverSQLite, 2)
		s, err := migratetest.ParseShape(tampered[name])
		require.NoError(t, err)
		s.Tables["synth_item"]["extra"] = "TEXT"
		tampered[name] = s.JSON()
		got := joined(ProveHistory(t, b, h, tampered, nil))
		assert.Contains(t, got, name)
		assert.Contains(t, got, "synth_item.extra")
	})
	t.Run("a cut version with no golden shape", func(t *testing.T) {
		missing := map[string][]byte{}
		got := joined(ProveHistory(t, b, h, missing, nil))
		assert.Contains(t, got, "ARBOR_WRITE_SHAPES")
		assert.Contains(t, got, migratetest.ShapeFileName(migratetest.SynthStore, domain.DriverSQLite, 1))
	})
	t.Run("a golden shape of a version the history does not have", func(t *testing.T) {
		extra := map[string][]byte{}
		for k, v := range dir {
			extra[k] = v
		}
		extra[migratetest.ShapeFileName(migratetest.SynthStore, domain.DriverSQLite, 9)] = []byte("{}")
		got := joined(ProveHistory(t, b, h, extra, nil))
		assert.Contains(t, got, "v9")
	})
}

func TestMigrationsEqualBootstrap(t *testing.T) {
	golden := readShapes(t)
	write := shapeWriter(t)
	for _, h := range realHistories(domain.DriverSQLite) {
		t.Run(h.Store, func(t *testing.T) {
			assert.Empty(t, ProveHistory(t, sqliteBuilder{}, h, golden, write))
		})
	}
}

// readShapes is schema/shapes.
func readShapes(t testing.TB) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	entries, err := os.ReadDir("schema/shapes")
	require.NoError(t, err, "schema/shapes is committed beside schema.lock")
	for _, e := range entries {
		if _, _, _, ok := migratetest.ParseShapeFileName(e.Name()); !ok {
			continue
		}
		b, err := os.ReadFile(filepath.Join("schema/shapes", e.Name()))
		require.NoError(t, err)
		out[e.Name()] = b
	}
	return out
}

// shapeWriter writes a golden shape when ARBOR_WRITE_SHAPES is set (as
// web_fixtures_test.go writes the served views): the one way a golden file
// is made.
func shapeWriter(t testing.TB) func(name string, doc []byte) {
	if os.Getenv("ARBOR_WRITE_SHAPES") == "" {
		return nil
	}
	return func(name string, doc []byte) {
		require.NoError(t, os.WriteFile(filepath.Join("schema/shapes", name), doc, 0o644))
	}
}
