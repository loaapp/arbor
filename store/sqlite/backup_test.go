package sqlite_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/sqlite"
)

// The pre-migrate backup (docs/2026-12-29-design-migrations.md §8): a
// consistent copy beside the file, named by the step it precedes, in the
// file's own mode, never over another backup, and only where the disk has
// the room for it.

func seededFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "arbor.db")
	s, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	_, err = s.DB().Exec(`CREATE TABLE seeded (id TEXT PRIMARY KEY, body TEXT)`)
	require.NoError(t, err)
	_, err = s.DB().Exec(`INSERT INTO seeded VALUES ('a', 'one'), ('b', 'two')`)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	return path
}

func plenty(string) (uint64, error) { return 1 << 40, nil }

func TestPreMigrateBackupIsNamedByTheStepAndKeepsTheFilesMode(t *testing.T) {
	path := seededFile(t)
	require.NoError(t, os.Chmod(path, 0o600))
	dst, err := sqlite.PreMigrateBackup(context.Background(), path, "3-5", plenty)
	require.NoError(t, err)
	assert.Equal(t, path+".pre-migrate-3-5", dst)
	info, err := os.Stat(dst)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the backup is as sensitive as the database")

	b, err := sqlite.OpenBeside(dst)
	require.NoError(t, err)
	defer b.Close()
	var n int
	require.NoError(t, b.DB().QueryRow(`SELECT count(*) FROM seeded`).Scan(&n))
	assert.Equal(t, 2, n)
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	for _, e := range entries {
		assert.NotContains(t, e.Name(), ".partial", "no half-written copy is left")
	}
}

func TestPreMigrateBackupNeverReplacesAnEarlierOne(t *testing.T) {
	path := seededFile(t)
	first, err := sqlite.PreMigrateBackup(context.Background(), path, "1-2", plenty)
	require.NoError(t, err)
	before, err := os.ReadFile(first)
	require.NoError(t, err)
	second, err := sqlite.PreMigrateBackup(context.Background(), path, "1-2", plenty)
	require.NoError(t, err)
	assert.Equal(t, first+".2", second)
	third, err := sqlite.PreMigrateBackup(context.Background(), path, "1-2", plenty)
	require.NoError(t, err)
	assert.Equal(t, first+".3", third)
	after, err := os.ReadFile(first)
	require.NoError(t, err)
	assert.Equal(t, before, after, "the first backup is untouched")
}

func TestPreMigrateBackupRefusesWhenTheDiskLacksTheRoom(t *testing.T) {
	path := seededFile(t)
	info, err := os.Stat(path)
	require.NoError(t, err)

	var asked string
	short := func(dir string) (uint64, error) { asked = dir; return uint64(info.Size()) - 1, nil }
	dst, err := sqlite.PreMigrateBackup(context.Background(), path, "1-2", short)
	require.Error(t, err)
	assert.Empty(t, dst)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateNoSpace), "%v", err)
	assert.Equal(t, filepath.Dir(path), asked, "the room is asked where the backup would be written")
	assert.Contains(t, err.Error(), "--no-backup", "the way out is named")
	_, statErr := os.Stat(path + ".pre-migrate-1-2")
	assert.True(t, os.IsNotExist(statErr), "nothing was written")

	// exactly the file's size is room enough
	exact := func(string) (uint64, error) { return uint64(info.Size()), nil }
	_, err = sqlite.PreMigrateBackup(context.Background(), path, "1-2", exact)
	require.NoError(t, err)
}

func TestPreMigrateBackupCountsTheWALInTheRoomItNeeds(t *testing.T) {
	path := seededFile(t)
	require.NoError(t, os.WriteFile(path+"-wal", make([]byte, 10_000), 0o644))
	info, err := os.Stat(path)
	require.NoError(t, err)
	short := func(string) (uint64, error) { return uint64(info.Size()) + 9_999, nil }
	_, err = sqlite.PreMigrateBackup(context.Background(), path, "1-2", short)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateNoSpace), "%v", err)
}

func TestPreMigrateBackupOfAMissingFileFails(t *testing.T) {
	_, err := sqlite.PreMigrateBackup(context.Background(), filepath.Join(t.TempDir(), "none.db"), "1-2", plenty)
	require.Error(t, err)
}
