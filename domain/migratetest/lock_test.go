package migratetest_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/migratetest"
)

const baseLock = `# a header
kernel 1 baseline baseline v1.0.0 aaaa
kernel 2 add_note expand unreleased bbbb
catalog 1 baseline baseline v1.0.0 cccc
`

func parse(t *testing.T, s string) []migratetest.LockEntry {
	t.Helper()
	es, err := migratetest.ParseLock(s)
	require.NoError(t, err)
	return es
}

func TestTheLockIsParsedByLine(t *testing.T) {
	es := parse(t, baseLock)
	require.Len(t, es, 3)
	assert.Equal(t, migratetest.LockEntry{Store: "kernel", Version: 2, Name: "add_note", Kind: "expand", Release: "unreleased", Checksum: "bbbb"}, es[1])
	for _, bad := range []string{"kernel 1 baseline", "kernel x baseline baseline v1 aa", "kernel 1 a b c d\nkernel 1 a b c d"} {
		_, err := migratetest.ParseLock(bad)
		assert.Error(t, err, bad)
	}
}

// The released migration edited: the one proof the brief asks of the lock
// itself (design §3: a migration listed in the previous tag's lock may not
// change).
func TestAReleasedMigrationThatChangedIsFound(t *testing.T) {
	base := parse(t, baseLock)
	edited := parse(t, strings.Replace(baseLock, "aaaa", "a0a0", 1))
	got := migratetest.ReleasedLockChanges(base, edited)
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "kernel/1")
	assert.Contains(t, got[0], "baseline")

	removed := parse(t, strings.Replace(baseLock, "catalog 1 baseline baseline v1.0.0 cccc\n", "", 1))
	got = migratetest.ReleasedLockChanges(base, removed)
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "catalog/1")

	reRelease := parse(t, strings.Replace(baseLock, "kernel 1 baseline baseline v1.0.0 aaaa", "kernel 1 baseline baseline v1.0.1 aaaa", 1))
	assert.Len(t, migratetest.ReleasedLockChanges(base, reRelease), 1, "the release a migration names is part of what never changes")
}

func TestAnUnreleasedMigrationMayChangeAndNewOnesMayBeAdded(t *testing.T) {
	base := parse(t, baseLock)
	cur := parse(t, strings.Replace(baseLock, "bbbb", "b1b1", 1)+"kernel 3 more expand unreleased dddd\ncatalog 2 x expand unreleased eeee\n")
	assert.Empty(t, migratetest.ReleasedLockChanges(base, cur))
	gone := parse(t, strings.Replace(baseLock, "kernel 2 add_note expand unreleased bbbb\n", "", 1))
	assert.Empty(t, migratetest.ReleasedLockChanges(base, gone), "an unreleased migration may be withdrawn")
}

func TestShapeFileNamesRoundTrip(t *testing.T) {
	n := migratetest.ShapeFileName("kernel", "postgres", 12)
	assert.Equal(t, "kernel-postgres-v12.json", n)
	s, d, v, ok := migratetest.ParseShapeFileName(n)
	assert.True(t, ok)
	assert.Equal(t, [3]any{"kernel", "postgres", 12}, [3]any{s, d, v})
	for _, bad := range []string{"kernel-v1.json", "kernel-oracle-v1.json", "kernel-sqlite-vx.json", "README.md"} {
		_, _, _, ok := migratetest.ParseShapeFileName(bad)
		assert.False(t, ok, bad)
	}
}

// A golden shape moves only with its migration: the edit of the DDL that
// forgot the migration regenerates the golden file and nothing else.
func TestAShapeThatChangedWithNoChangeToItsMigrationIsFound(t *testing.T) {
	lock := parse(t, baseLock)
	v1, v2 := migratetest.ShapeFileName("kernel", "sqlite", 1), migratetest.ShapeFileName("kernel", "sqlite", 2)
	base := map[string][]byte{v1: []byte("one"), v2: []byte("two")}

	assert.Empty(t, migratetest.ShapeChangesAgainstBase(lock, lock, base, map[string][]byte{v1: []byte("one"), v2: []byte("two")}))

	// the DDL changed, the golden file was regenerated, the migration was not
	got := migratetest.ShapeChangesAgainstBase(lock, lock, base, map[string][]byte{v1: []byte("one"), v2: []byte("two!")})
	require.Len(t, got, 1)
	assert.Contains(t, got[0], v2)
	assert.Contains(t, got[0], "migration did not")

	// a released version's shape never changes, whatever else changed
	changedLock := parse(t, strings.Replace(baseLock, "aaaa", "a0a0", 1))
	got = migratetest.ShapeChangesAgainstBase(lock, changedLock, base, map[string][]byte{v1: []byte("one!"), v2: []byte("two")})
	require.Len(t, got, 1)
	assert.Contains(t, got[0], v1)
	assert.Contains(t, got[0], "released")

	// an unreleased version's shape moves with its migration's checksum
	movedLock := parse(t, strings.Replace(baseLock, "bbbb", "b1b1", 1))
	assert.Empty(t, migratetest.ShapeChangesAgainstBase(lock, movedLock, base, map[string][]byte{v1: []byte("one"), v2: []byte("two!")}))

	// a golden file deleted
	got = migratetest.ShapeChangesAgainstBase(lock, lock, base, map[string][]byte{v1: []byte("one")})
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "deleted")
}
