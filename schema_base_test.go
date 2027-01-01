package arbor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/migratetest"
)

// The tree a pull request is compared with (docs/2026-12-29-design-
// migrations.md §3 and §4): schema.lock and schema/shapes as the branch it
// goes to holds them. scripts/migrations-against-base.sh puts them in a
// directory and runs TestMigrationsAgainstTheBase with ARBOR_BASE_DIR set to
// it; the release gate (wave M8) does the same with the previous tag's.

func readLock(dir string) ([]migratetest.LockEntry, error) {
	b, err := os.ReadFile(filepath.Join(dir, "schema.lock"))
	if err != nil {
		return nil, err
	}
	return migratetest.ParseLock(string(b))
}

func readShapeDir(dir string) (map[string][]byte, error) {
	out := map[string][]byte{}
	entries, err := os.ReadDir(filepath.Join(dir, "schema", "shapes"))
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if _, _, _, ok := migratetest.ParseShapeFileName(e.Name()); !ok {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "schema", "shapes", e.Name()))
		if err != nil {
			return nil, err
		}
		out[e.Name()] = b
	}
	return out, nil
}

// againstBase is what the tree at dir (the repository's root) changed of
// the base's, that it had no right to: a released line of schema.lock, a
// golden shape that moved with no change to its migration.
func againstBase(base, dir string) ([]string, error) {
	baseLock, err := readLock(base)
	if err != nil {
		return nil, fmt.Errorf("the base's schema.lock: %w", err)
	}
	curLock, err := readLock(dir)
	if err != nil {
		return nil, err
	}
	baseShapes, err := readShapeDir(base)
	if err != nil {
		return nil, err
	}
	curShapes, err := readShapeDir(dir)
	if err != nil {
		return nil, err
	}
	out := migratetest.ReleasedLockChanges(baseLock, curLock)
	return append(out, migratetest.ShapeChangesAgainstBase(baseLock, curLock, baseShapes, curShapes)...), nil
}

// TestMigrationsAgainstTheBase is the pull request's comparison with the
// branch it goes to; it has no base to compare with when run alone, and says
// so. The script that runs it (and fails when it did not) is CI's.
func TestMigrationsAgainstTheBase(t *testing.T) {
	base := os.Getenv("ARBOR_BASE_DIR")
	if base == "" {
		t.Skip("ARBOR_BASE_DIR names the base's schema.lock and schema/shapes: scripts/migrations-against-base.sh runs this test with it, and fails when it did not run")
	}
	problems, err := againstBase(base, ".")
	require.NoError(t, err)
	for _, p := range problems {
		t.Error(p)
	}
}

// The comparison finds what it is for, on trees written to a directory: the
// edited released migration of the brief, and the DDL edit that forgot its
// migration.
func TestTheBaseComparisonFindsAnEditedReleasedMigrationAndAForgottenOne(t *testing.T) {
	const lock = "# header\nkernel 1 baseline baseline v1.0.0 aaaa\nkernel 2 add_note expand unreleased bbbb\n"
	tree := func(t *testing.T, lock string, shapes map[string]string) string {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "schema", "shapes"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "schema.lock"), []byte(lock), 0o644))
		for name, body := range shapes {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "schema", "shapes", name), []byte(body), 0o644))
		}
		return dir
	}
	v1 := migratetest.ShapeFileName("kernel", "sqlite", 1)
	v2 := migratetest.ShapeFileName("kernel", "sqlite", 2)
	base := tree(t, lock, map[string]string{v1: "one", v2: "two"})

	same, err := againstBase(base, tree(t, lock, map[string]string{v1: "one", v2: "two"}))
	require.NoError(t, err)
	assert.Empty(t, same)

	// an edited released migration: its line in the lock changed
	edited, err := againstBase(base, tree(t, strings.Replace(lock, "aaaa", "a0a0", 1), map[string]string{v1: "one", v2: "two"}))
	require.NoError(t, err)
	require.Len(t, edited, 1)
	assert.Contains(t, edited[0], "kernel/1")
	assert.Contains(t, edited[0], "released in v1.0.0")

	// the DDL changed, the golden shape was regenerated, no migration was added or changed
	forgot, err := againstBase(base, tree(t, lock, map[string]string{v1: "one", v2: "two, and a column"}))
	require.NoError(t, err)
	require.Len(t, forgot, 1)
	assert.Contains(t, forgot[0], "its migration did not")

	// the same edit with its migration (the unreleased one's line moved) is the work in progress it looks like
	progress, err := againstBase(base, tree(t, strings.Replace(lock, "bbbb", "b1b1", 1), map[string]string{v1: "one", v2: "two, and a column"}))
	require.NoError(t, err)
	assert.Empty(t, progress)
}

// Every golden shape names a store and a driver there is, and a version its
// history has or may have.
func TestNoGoldenShapeIsOrphaned(t *testing.T) {
	stores := map[string]int{}
	for _, s := range schemaStores() {
		ms, err := s.migrations()
		require.NoError(t, err)
		stores[s.name] = len(ms)
	}
	for name := range readShapes(t) {
		store, _, v, ok := migratetest.ParseShapeFileName(name)
		require.True(t, ok)
		n, known := stores[store]
		if assert.True(t, known, "%s: no store %s", name, store) {
			assert.LessOrEqual(t, v, n, "%s: version %d, and the history ends at %d", name, v, n)
		}
	}
}

// The routine rules (design §6, wave M6): the routines of each release's
// last kernel version are all in the next release's, under the same
// signatures. Vacuous until the golden shapes are cut with a second named
// release; the function is proved on synthetic releases in migratetest.
func TestEveryReleaseRetainsTheRoutinesOfThePreviousOne(t *testing.T) {
	lock, err := readLock(".")
	require.NoError(t, err)
	shapes, err := readShapeDir(".")
	require.NoError(t, err)
	for _, p := range migratetest.ReleaseRoutineProblems(lock, "kernel", shapes) {
		t.Error(p)
	}
}
