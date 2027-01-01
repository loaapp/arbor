package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/store/sqlite"
)

// `arbor admin migrate` and its flags, over a SQLite file and the
// synthetic history that stands in for real migrations until the baseline
// (design wave M2).

type migrateRun struct {
	out, errOut string
	err         error
}

func (r migrateRun) exit() int {
	if r.err == nil {
		return 0
	}
	return ExitCode(r.err)
}

// runMigrate runs `arbor admin migrate <args>` on the file at path with the
// history ms; stderr is what Main prints for the error.
func runMigrate(t *testing.T, path string, ms []domain.Migration, args ...string) migrateRun {
	t.Helper()
	cfg := &cliConfig{}
	cfg.Store = "sqlite:" + path
	cfg.migrateOpts = []arbor.MigrateOption{arbor.WithMigrations(ms)}
	c := newAdminCmd(cfg)
	var out, errb bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&errb)
	c.SetArgs(append([]string{"migrate"}, args...))
	c.SilenceUsage, c.SilenceErrors = true, true
	cmd, err := c.ExecuteContextC(context.Background())
	if err != nil {
		printError(&errb, err, jsonSet(cmd))
	}
	return migrateRun{out.String(), errb.String(), err}
}

func fileHash(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return sha256.Sum256(b)
}

func dirListing(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	require.NoError(t, err)
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

func TestAdminMigratePlanWritesNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")

	// no database yet: a plan creates no file
	r := runMigrate(t, path, migratetest.Synth(), "--plan")
	require.NoError(t, r.err)
	assert.Contains(t, r.out, "CREATE TABLE synth_item")
	assert.Contains(t, r.out, "apply 1 baseline")
	assert.Empty(t, dirListing(t, dir), "--plan on no database made no file, no lock, no table")

	// a database one behind: nothing of it changes
	require.NoError(t, runMigrate(t, path, migratetest.Synth()[:1]).err)
	before, listing := fileHash(t, path), dirListing(t, dir)
	r = runMigrate(t, path, migratetest.Synth(), "--plan", "--json")
	require.NoError(t, r.err)
	var plan domain.PlanView
	require.NoError(t, json.Unmarshal([]byte(r.out), &plan), r.out)
	assert.Equal(t, "sqlite", plan.Driver)
	assert.False(t, plan.Empty)
	require.Len(t, plan.Stores, 1)
	assert.Equal(t, domain.PlanStoreView{Store: "synth", Found: 1, Wanted: 3, Steps: []domain.PlanStepView{
		// a step says the release it belongs to and its floor (wave M6)
		{Version: 2, Name: "add_note", Kind: domain.MigrationExpand, Release: "v0.0.2", Floor: "v0.0.1", SQL: "ALTER TABLE synth_item ADD COLUMN note TEXT;"},
		{Version: 3, Name: "index_note", Kind: domain.MigrationExpand, Release: "v0.0.2", Floor: "v0.0.1", SQL: "CREATE INDEX synth_item_note_idx ON synth_item (note);"},
	}}, plan.Stores[0])
	assert.Equal(t, before, fileHash(t, path), "the file is byte for byte what it was")
	assert.Equal(t, listing, dirListing(t, dir))
	// and the plan is what the next run applies
	r = runMigrate(t, path, migratetest.Synth(), "--check")
	assert.Equal(t, 5, r.exit(), "still behind: --plan applied nothing")
}

func TestAdminMigrateCheckExitsNonZeroWhenBehind(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")
	require.NoError(t, runMigrate(t, path, migratetest.Synth()[:2]).err)

	r := runMigrate(t, path, migratetest.Synth(), "--check", "--json")
	require.Error(t, r.err)
	assert.Equal(t, 5, r.exit(), "conflict is exit 5 at the edge, whatever the code")
	var env struct{ Code, Reason string }
	require.NoError(t, json.Unmarshal([]byte(r.errOut), &env), r.errOut)
	assert.Equal(t, domain.CodeSchemaBehind, env.Code)
	assert.Contains(t, env.Reason, "arbor admin migrate")
	assert.Empty(t, r.out)
	assert.Len(t, migrationRowsOf(t, path), 2, "--check applied nothing")

	// ahead is also refused, with its own code
	r = runMigrate(t, path, migratetest.Synth()[:1], "--check", "--json")
	assert.Equal(t, 5, r.exit())
	require.NoError(t, json.Unmarshal([]byte(r.errOut), &env))
	assert.Equal(t, domain.CodeSchemaAhead, env.Code)

	// at the version: exit 0 and the versions
	require.NoError(t, runMigrate(t, path, migratetest.Synth()).err)
	r = runMigrate(t, path, migratetest.Synth(), "--check", "--json")
	require.NoError(t, r.err)
	assert.Equal(t, 0, r.exit())
	var ok struct {
		Current bool                  `json:"current"`
		Stores  []domain.StoreVersion `json:"stores"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.out), &ok), r.out)
	assert.True(t, ok.Current)
	assert.Equal(t, []domain.StoreVersion{{Store: "synth", Found: 3, Wanted: 3}}, ok.Stores)

	// a binary with no history is always current; no database is current too
	r = runMigrate(t, filepath.Join(dir, "none.db"), nil, "--check")
	require.NoError(t, r.err)
	_, err := os.Stat(filepath.Join(dir, "none.db"))
	assert.True(t, os.IsNotExist(err), "--check made no file")
	r = runMigrate(t, filepath.Join(dir, "none.db"), migratetest.Synth(), "--check")
	assert.Equal(t, 5, r.exit(), "no database is behind a binary that has migrations")
}

func TestAdminMigrateApplyPrintsWhatItDidAndTheVersions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	r := runMigrate(t, path, migratetest.Synth(), "--json")
	require.NoError(t, r.err)
	var rep domain.ReportView
	require.NoError(t, json.Unmarshal([]byte(r.out), &rep), r.out)
	require.Len(t, rep.Applied, 3)
	assert.Equal(t, domain.AppliedView{Store: "synth", Version: 1, Name: "baseline", Kind: domain.MigrationBaseline}, rep.Applied[0])
	assert.Equal(t, []domain.StoreVersion{{Store: "synth", Found: 3, Wanted: 3}}, rep.Stores)

	r = runMigrate(t, path, migratetest.Synth())
	require.NoError(t, r.err)
	assert.Contains(t, r.out, "nothing to apply")
	assert.Contains(t, r.out, "synth: version 3")
}

func TestAdminMigrateOnlyLimitsTheRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	r := runMigrate(t, path, migratetest.Two(), "--plan", "--only", "other", "--json")
	require.NoError(t, r.err)
	var plan domain.PlanView
	require.NoError(t, json.Unmarshal([]byte(r.out), &plan))
	require.Len(t, plan.Stores, 1)
	assert.Equal(t, "other", plan.Stores[0].Store)

	r = runMigrate(t, path, migratetest.Two(), "--only", "other")
	require.NoError(t, r.err)
	rows := migrationRowsOf(t, path)
	require.Len(t, rows, 2)
	for _, row := range rows {
		assert.Equal(t, "other", row.Store, "only the named store's migrations ran")
	}
	// the other store is still behind, and --only does not hide it from --check of all
	assert.Equal(t, 5, runMigrate(t, path, migratetest.Two(), "--check").exit())
	assert.Equal(t, 0, runMigrate(t, path, migratetest.Two(), "--check", "--only", "other").exit())

	r = runMigrate(t, path, migratetest.Two(), "--only", "nope", "--json")
	assert.Equal(t, 2, r.exit(), "an unknown store is a request error")
	var env struct {
		Code    string
		Details []struct{ Field string }
	}
	require.NoError(t, json.Unmarshal([]byte(r.errOut), &env), r.errOut)
	assert.Equal(t, "req.invalid.params", env.Code)
	require.NotEmpty(t, env.Details)
	assert.Equal(t, "store", env.Details[0].Field)
	assert.Len(t, migrationRowsOf(t, path), 2)
}

func TestAdminMigratePlanAndCheckAreExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	r := runMigrate(t, path, migratetest.Synth(), "--plan", "--check")
	assert.Equal(t, 2, r.exit())
	_, err := os.Stat(path)
	assert.True(t, os.IsNotExist(err))
}

// Applying a migration is not a destructive command in CLAUDE.md's sense
// (it takes no --yes): up only, an expand keeps the old binary working, and
// the undo of the rest is the backup (docs/2026-12-29-design-migrations.md
// §3, M-D3). The command says so. Wave M5 adds --yes for one thing only:
// --no-backup, the flag that waives the undo.
func TestAdminMigrateIsNotDestructive(t *testing.T) {
	c, _, err := newAdminCmd(&cliConfig{}).Find([]string{"migrate"})
	require.NoError(t, err)
	assert.Contains(t, c.Long, "not a destructive command")
	path := filepath.Join(t.TempDir(), "arbor.db")
	require.NoError(t, runMigrate(t, path, migratetest.Synth()).err, "no --yes asked")
}

func backupFiles(t *testing.T, path string) []string {
	t.Helper()
	got, err := filepath.Glob(path + ".pre-migrate-*")
	require.NoError(t, err)
	return got
}

func TestAdminMigrateWritesAndNamesTheBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	require.NoError(t, runMigrate(t, path, migratetest.Synth()[:1]).err)

	r := runMigrate(t, path, migratetest.Synth())
	require.NoError(t, r.err)
	backups := backupFiles(t, path)
	require.Len(t, backups, 1)
	assert.Contains(t, r.out, "backup: "+backups[0])
	assert.Contains(t, r.out, "cp ", "the way back is printed")

	// --json says it too
	path2 := filepath.Join(t.TempDir(), "arbor.db")
	require.NoError(t, runMigrate(t, path2, migratetest.Synth()[:1]).err)
	r = runMigrate(t, path2, migratetest.Synth(), "--json")
	require.NoError(t, r.err)
	var rep domain.ReportView
	require.NoError(t, json.Unmarshal([]byte(r.out), &rep), r.out)
	assert.Equal(t, backupFiles(t, path2)[0], rep.Backup)
}

func TestAdminMigrateNoBackupNeedsYes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	require.NoError(t, runMigrate(t, path, migratetest.Synth()[:1]).err)

	r := runMigrate(t, path, migratetest.Synth(), "--no-backup")
	assert.Equal(t, 2, r.exit(), "refused before anything is sent")
	assert.Contains(t, r.errOut, "--yes")
	assert.Len(t, migrationRowsOf(t, path), 1, "nothing ran")
	assert.Empty(t, backupFiles(t, path))

	r = runMigrate(t, path, migratetest.Synth(), "--no-backup", "--json")
	assert.Equal(t, 2, r.exit(), "and --json never asks")

	r = runMigrate(t, path, migratetest.Synth(), "--no-backup", "--yes")
	require.NoError(t, r.err)
	assert.Empty(t, backupFiles(t, path), "no backup")
	assert.Len(t, migrationRowsOf(t, path), 3)
}

func TestAdminMigrateYesWithoutNoBackupChangesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	require.NoError(t, runMigrate(t, path, migratetest.Synth()[:1]).err)
	require.NoError(t, runMigrate(t, path, migratetest.Synth(), "--yes").err)
	assert.Len(t, backupFiles(t, path), 1, "--yes waives nothing by itself")
}

func TestAdminMigrateAgainstARunningNodeIsRefusedWithExitFive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	require.NoError(t, runMigrate(t, path, migratetest.Synth()[:1]).err)
	node, err := sqlite.Open(path)
	require.NoError(t, err)
	defer node.Close()
	r := runMigrate(t, path, migratetest.Synth(), "--json")
	assert.Equal(t, 5, r.exit())
	var env struct{ Code string }
	require.NoError(t, json.Unmarshal([]byte(r.errOut), &env), r.errOut)
	assert.Equal(t, domain.CodeMigrateRunning, env.Code)
	assert.Empty(t, backupFiles(t, path))
}

func migrationRowsOf(t *testing.T, path string) []domain.MigrationRow {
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

// A contract step is its own flag (wave M6): without --contract a run applies
// what comes before it and says the rest is deferred, and the database is
// still at a version this binary runs on.
func TestAdminMigrateLeavesAContractStepForItsFlag(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	require.NoError(t, runMigrate(t, path, migratetest.SynthFleet()[:2]).err)

	plan := runMigrate(t, path, migratetest.SynthFleet(), "--plan")
	require.NoError(t, plan.err)
	assert.Contains(t, plan.out, "deferred 3 drop_note (contract)")
	assert.NotContains(t, plan.out, "nothing to apply", "a deferred step is not nothing")

	var pv domain.PlanView
	js := runMigrate(t, path, migratetest.SynthFleet(), "--plan", "--json")
	require.NoError(t, js.err)
	require.NoError(t, json.Unmarshal([]byte(js.out), &pv), js.out)
	step := pv.Stores[0].Steps[0]
	assert.True(t, step.Deferred)
	assert.Equal(t, "v0.0.3", step.Release)
	assert.Equal(t, "v0.0.2", step.Floor)

	run := runMigrate(t, path, migratetest.SynthFleet())
	require.NoError(t, run.err)
	assert.Contains(t, run.out, "deferred synth 3 drop_note (contract)")
	assert.Contains(t, run.out, "--contract")
	var rep domain.ReportView
	js = runMigrate(t, path, migratetest.SynthFleet(), "--json")
	require.NoError(t, js.err)
	require.NoError(t, json.Unmarshal([]byte(js.out), &rep), js.out)
	require.Len(t, rep.Deferred, 1)
	assert.Equal(t, 3, rep.Deferred[0].Version)

	check := runMigrate(t, path, migratetest.SynthFleet(), "--check")
	require.NoError(t, check.err, "a contract to come is not a database behind")

	done := runMigrate(t, path, migratetest.SynthFleet(), "--contract")
	require.NoError(t, done.err)
	assert.Contains(t, done.out, "applied synth 3 drop_note (contract)")
	assert.NotContains(t, done.out, "deferred")
}

// SQLite chains through every release in one run: a file has no fleet.
func TestAdminMigrateOnSQLiteChainsThroughReleases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	require.NoError(t, runMigrate(t, path, migratetest.SynthFleet()[:1]).err)
	r := runMigrate(t, path, migratetest.SynthFleet(), "--contract")
	require.NoError(t, r.err, "two releases past the database, in one run")
	assert.Contains(t, r.out, "applied synth 2 add_note")
	assert.Contains(t, r.out, "applied synth 3 drop_note")
}

func TestAdminMigrateContractAndOfflineAreNotForCheck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	for _, flag := range []string{"--contract", "--offline"} {
		r := runMigrate(t, path, migratetest.SynthFleet(), "--check", flag)
		require.Error(t, r.err, flag)
		assert.Equal(t, 2, r.exit(), flag)
	}
}
