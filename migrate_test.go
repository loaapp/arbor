package arbor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/store/sqlite"
)

// `arbor admin migrate` on a SQLite file, over the runner, with the
// synthetic history standing in for real migrations until the baseline.

func migrateConfig(t *testing.T) (Config, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "arbor.db")
	return Config{Store: "sqlite:" + path}, path
}

func migrationRows(t *testing.T, path string) []domain.MigrationRow {
	t.Helper()
	s, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	defer s.Close()
	rows, exists, err := sqlite.NewMigrationBackend(s.DB(), path).Rows(context.Background())
	require.NoError(t, err)
	if !exists {
		return nil
	}
	return rows
}

func TestMigrateSQLiteAppliesTheHistory(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth()), WithMigrateBinary("v-test")))

	rows := migrationRows(t, path)
	require.Len(t, rows, 3)
	assert.Equal(t, "v-test", rows[0].Binary)

	// the version table is no store's: the node's schema check does not see it
	s, err := sqlite.Open(path)
	require.NoError(t, err)
	require.NoError(t, checkSchema(ctx, s, "kernel"))
	require.NoError(t, s.Close(), "a node holds the file against a migration")

	// and a second run has nothing to do
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth())))
	assert.Len(t, migrationRows(t, path), 3)
}

func TestMigrateWithNoMigrationsOnlyMakesTheVersionTable(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	require.NoError(t, Migrate(ctx, cfg, WithMigrations([]domain.Migration{})))
	assert.Empty(t, migrationRows(t, path))
	s, err := sqlite.Open(path)
	require.NoError(t, err)
	defer s.Close()
	var n int
	require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 'arbor_migration'`).Scan(&n))
	assert.Equal(t, 1, n)
	require.NoError(t, checkSchema(ctx, s, "kernel"))
}

func TestMigratePlanWritesNothing(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	plan, err := MigratePlan(ctx, cfg, WithMigrations(migratetest.Synth()))
	require.NoError(t, err)
	assert.Len(t, plan.Stores[0].Steps, 3)
	assert.Contains(t, plan.Text(), "CREATE TABLE synth_item")
	_, err = os.Stat(path)
	assert.True(t, os.IsNotExist(err), "a plan creates no file")

	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth()[:1])))
	plan, err = MigratePlan(ctx, cfg, WithMigrations(migratetest.Synth()))
	require.NoError(t, err)
	assert.Len(t, plan.Stores[0].Steps, 2, "versions 2 and 3 are left")
	assert.Len(t, migrationRows(t, path), 1, "a plan applied nothing")
}

func TestMigrateIsRefusedWhileANodeHoldsTheFile(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	node, err := sqlite.Open(path)
	require.NoError(t, err)
	err = Migrate(ctx, cfg, WithMigrations(migratetest.Synth()))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateRunning), "%v", err)
	assert.Contains(t, err.Error(), "pid")
	require.NoError(t, node.Close())
	assert.Empty(t, migrationRows(t, path))
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth())))
}

func TestMigrateRefusesADatabaseAheadOrDiverged(t *testing.T) {
	ctx := context.Background()
	cfg, _ := migrateConfig(t)
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth())))

	err := Migrate(ctx, cfg, WithMigrations(migratetest.Synth()[:2]))
	assert.True(t, domain.HasCode(err, domain.CodeSchemaAhead), "%v", err)
	err = Migrate(ctx, cfg, WithMigrations(migratetest.SynthEdited()))
	assert.True(t, domain.HasCode(err, domain.CodeSchemaDiverged), "%v", err)
}

func TestMigrateAnInMemoryStoreIsInvalid(t *testing.T) {
	err := Migrate(context.Background(), Config{InMemory: true})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// The pre-migrate backup, the space check, and the kill proof
// (docs/2026-12-29-design-migrations.md §8, wave M5).

func backupsOf(t *testing.T, path string) []string {
	t.Helper()
	got, err := filepath.Glob(path + ".pre-migrate-*")
	require.NoError(t, err)
	return got
}

func tableDump(t *testing.T, path string) map[string][][]any {
	t.Helper()
	s, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	defer s.Close()
	names, err := s.DB().Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	require.NoError(t, err)
	var tables []string
	for names.Next() {
		var n string
		require.NoError(t, names.Scan(&n))
		tables = append(tables, n)
	}
	require.NoError(t, names.Err())
	require.NoError(t, names.Close())
	out := map[string][][]any{}
	for _, tbl := range tables {
		rs, err := s.DB().Query(`SELECT * FROM "` + tbl + `" ORDER BY 1, 2`)
		require.NoError(t, err)
		cols, _ := rs.Columns()
		for rs.Next() {
			row := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range row {
				ptrs[i] = &row[i]
			}
			require.NoError(t, rs.Scan(ptrs...))
			out[tbl] = append(out[tbl], row)
		}
		require.NoError(t, rs.Close())
	}
	return out
}

func seedSynth(t *testing.T, path string) {
	t.Helper()
	s, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	defer s.Close()
	_, err = s.DB().Exec(`INSERT INTO synth_item (id, body) VALUES ('a', 'one'), ('b', 'two')`)
	require.NoError(t, err)
}

func TestAMigrationOfADatabaseWithDataWritesABackupFirst(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	rep, err := MigrateReport(ctx, cfg, WithMigrations(migratetest.Synth()[:1]))
	require.NoError(t, err)
	assert.Empty(t, rep.Backup, "a database the run just made has nothing to back up")
	assert.Empty(t, backupsOf(t, path))
	seedSynth(t, path)
	before := tableDump(t, path)

	rep, err = MigrateReport(ctx, cfg, WithMigrations(migratetest.Synth()))
	require.NoError(t, err)
	assert.Equal(t, path+".pre-migrate-1-3", rep.Backup, "named by the versions it precedes: applied before, in the binary's list")
	assert.Equal(t, []string{rep.Backup}, backupsOf(t, path))
	assert.Equal(t, before, tableDump(t, rep.Backup), "the backup is the database as it was before the first step")
	assert.Len(t, migrationRows(t, rep.Backup), 1, "and holds the version it was at")
	assert.Len(t, migrationRows(t, path), 3)
}

func TestAMigrationTwiceInARowMakesOneBackupAndTouchesNothingTheSecondTime(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth()[:1])))
	seedSynth(t, path)

	first, err := MigrateReport(ctx, cfg, WithMigrations(migratetest.Synth()))
	require.NoError(t, err)
	require.NotEmpty(t, first.Backup)
	afterFirst := tableDump(t, path)

	second, err := MigrateReport(ctx, cfg, WithMigrations(migratetest.Synth()))
	require.NoError(t, err)
	assert.Empty(t, second.Applied)
	assert.Empty(t, second.Backup, "nothing to apply, nothing to back up")
	assert.Equal(t, []string{first.Backup}, backupsOf(t, path), "still the one backup")
	assert.Equal(t, afterFirst, tableDump(t, path))
	assert.Equal(t, 3, len(migrationRows(t, path)))
}

func TestNoBackupWritesNone(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth()[:1])))
	rep, err := MigrateReport(ctx, cfg, WithMigrations(migratetest.Synth()), WithMigrateNoBackup())
	require.NoError(t, err)
	assert.Empty(t, rep.Backup)
	assert.Empty(t, backupsOf(t, path))
	assert.Len(t, migrationRows(t, path), 3)
}

// The space check refuses before any step runs: the database is as it was,
// nothing is written beside it, and the refusal names the way out.
func TestMigrationRefusedWhenTheDiskCannotHoldTheBackup(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth()[:1])))
	seedSynth(t, path)
	info, err := os.Stat(path)
	require.NoError(t, err)
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	var asked string
	short := WithMigrateFreeSpace(func(dir string) (uint64, error) { asked = dir; return uint64(info.Size()) - 1, nil })
	_, err = MigrateReport(ctx, cfg, WithMigrations(migratetest.Synth()), short)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateNoSpace), "%v", err)
	assert.Equal(t, filepath.Dir(path), asked)
	assert.Empty(t, backupsOf(t, path))
	assert.Len(t, migrationRows(t, path), 1, "no step ran")
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, after[:len(before)], "the database file was not written")

	// with the backup waived the same run goes through
	_, err = MigrateReport(ctx, cfg, WithMigrations(migratetest.Synth()), short, WithMigrateNoBackup())
	require.NoError(t, err)
}

// The kill proof: a run interrupted at a step (a fault injected there: the
// second statement of a non-transactional step fails after the first took
// effect, which is what a killed process leaves) is restored from its
// backup, byte for byte, and then migrates cleanly.
func TestAMigrationInterruptedAtAStepIsRestoredFromItsBackupByteEqual(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth()[:2])))
	seedSynth(t, path)
	before := tableDump(t, path)

	rep, err := MigrateReport(ctx, cfg, WithMigrations(migratetest.SynthBlockedNonTx()))
	require.Error(t, err, "the step failed on its second statement")
	_ = rep
	backups := backupsOf(t, path)
	require.Len(t, backups, 1, "the backup was written before the step ran")
	assert.Contains(t, err.Error(), backups[0], "and the failure names it, so the operator knows where to restore from")
	assert.NotEqual(t, before, tableDump(t, path), "the interrupted database is not the one it began as: the unfinished step is recorded")
	assert.True(t, hasTable(t, path, "synth_item") && hasIndex(t, path, "synth_item_body_idx"), "the first statement took effect")

	// restore: the node is stopped, the file's own WAL and its shm are
	// removed, the backup is copied over it (docs/upgrading.md)
	_ = os.Remove(path + "-wal") // a clean close of the last handle has already removed both
	_ = os.Remove(path + "-shm")
	raw, err := os.ReadFile(backups[0])
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	restored, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, raw, restored, "byte for byte what the backup is")
	assert.Equal(t, before, tableDump(t, path), "and every row of every table is what it was before the run")
	assert.Len(t, migrationRows(t, path), 2)
	assert.False(t, hasIndex(t, path, "synth_item_body_idx"))

	// the restored database migrates with the unbroken history
	rep, err = MigrateReport(ctx, cfg, WithMigrations(migratetest.Synth()))
	require.NoError(t, err)
	assert.Len(t, rep.Applied, 1)
	assert.Len(t, backupsOf(t, path), 2, "a second run is a second backup, the first kept")
}

func hasTable(t *testing.T, path, name string) bool { return sqliteMaster(t, path, "table", name) }
func hasIndex(t *testing.T, path, name string) bool { return sqliteMaster(t, path, "index", name) }

func sqliteMaster(t *testing.T, path, kind, name string) bool {
	t.Helper()
	s, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	defer s.Close()
	var n int
	require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = ? AND name = ?`, kind, name).Scan(&n))
	return n > 0
}

// A node holding the file is refused before a backup is written or a step
// runs: the lock is the node's own flock, the same one arbor admin clone asks.
func TestMigrationAgainstARunningNodeWritesNoBackup(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth()[:1])))
	node, err := sqlite.Open(path)
	require.NoError(t, err)
	defer node.Close()
	_, err = MigrateReport(ctx, cfg, WithMigrations(migratetest.Synth()))
	assert.True(t, domain.HasCode(err, domain.CodeMigrateRunning), "%v", err)
	assert.Empty(t, backupsOf(t, path))
	assert.Len(t, migrationRows(t, path), 1)
}

// The backup is the file exactly as the operator had it: taken before the
// run (or the open it makes) writes anything. A file that lacks a table the
// binary's schema creates is the case the open would change.
func TestTheBackupIsTheFileAsItWasBeforeTheRunWroteAnything(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	require.NoError(t, Migrate(ctx, cfg, WithMigrations(migratetest.Synth()[:1])))
	seedSynth(t, path)
	s, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	_, err = s.DB().Exec(`DROP TABLE partition_erasing`)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	require.False(t, hasTableRO(t, path, "partition_erasing"))
	before := dumpRO(t, path)

	rep, err := MigrateReport(ctx, cfg, WithMigrations(migratetest.Synth()))
	require.NoError(t, err)
	require.NotEmpty(t, rep.Backup)

	assert.True(t, hasTableRO(t, path, "partition_erasing"), "the run's open made the table in the migrated file")
	assert.False(t, hasTableRO(t, rep.Backup, "partition_erasing"), "and the backup does not have it")
	assert.Equal(t, before, dumpRO(t, rep.Backup), "the backup's schema and rows are the original file's")
}

func hasTableRO(t *testing.T, path, name string) bool {
	t.Helper()
	_, ok := dumpRO(t, path)[name]
	return ok
}

// dumpRO is every table's rows, read through a read-only handle: reading the
// file must not be what changes it.
func dumpRO(t *testing.T, path string) map[string][][]any {
	t.Helper()
	db, err := sqlite.OpenReadOnly(path)
	require.NoError(t, err)
	defer db.Close()
	names, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	require.NoError(t, err)
	var tables []string
	for names.Next() {
		var n string
		require.NoError(t, names.Scan(&n))
		tables = append(tables, n)
	}
	require.NoError(t, names.Close())
	out := map[string][][]any{}
	for _, tbl := range tables {
		out[tbl] = nil
		rs, err := db.Query(`SELECT * FROM "` + tbl + `" ORDER BY 1, 2`)
		require.NoError(t, err)
		cols, _ := rs.Columns()
		for rs.Next() {
			row := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range row {
				ptrs[i] = &row[i]
			}
			require.NoError(t, rs.Scan(ptrs...))
			out[tbl] = append(out[tbl], row)
		}
		require.NoError(t, rs.Close())
	}
	return out
}
