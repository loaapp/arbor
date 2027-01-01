package memory_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/store/memory"
)

// memDatabase is the memory migration database as the contract suite sees
// it: the tables it "holds" are the statements committed steps ran.
type memDatabase struct {
	db    *memory.MigrationDatabase
	fixed bool
}

func newMemDatabase() *memDatabase {
	d := &memDatabase{db: memory.NewMigrationDatabase()}
	d.db.FailWhen(func(stmt string) error {
		if !d.fixed && strings.Contains(stmt, "synth_blocker") {
			return errors.New(`relation "synth_blocker" does not exist`)
		}
		return nil
	})
	return d
}

func (d *memDatabase) Backend(*testing.T) domain.MigrationBackend { return d.db.Backend() }

func (d *memDatabase) ran(substr ...string) bool {
	for _, s := range d.db.Executed() {
		ok := true
		for _, sub := range substr {
			ok = ok && strings.Contains(s, sub)
		}
		if ok {
			return true
		}
	}
	return false
}

func (d *memDatabase) HasTable(_ *testing.T, name string) bool { return d.ran("CREATE TABLE", name) }
func (d *memDatabase) HasColumn(_ *testing.T, table, column string) bool {
	// the statements committed, in order: the last word on the column wins
	has := false
	for _, s := range d.db.Executed() {
		switch {
		case strings.Contains(s, "ALTER TABLE "+table) && strings.Contains(s, "ADD COLUMN "+column):
			has = true
		case strings.Contains(s, "ALTER TABLE "+table) && strings.Contains(s, "DROP COLUMN "+column):
			has = false
		}
	}
	return has
}
func (d *memDatabase) HasIndex(_ *testing.T, name string) bool { return d.ran("CREATE INDEX", name) }
func (d *memDatabase) Fix(*testing.T)                          { d.fixed = true }
func (d *memDatabase) DeleteRow(_ *testing.T, store string, version int) {
	d.db.DeleteRow(store, version)
}
func (d *memDatabase) SetAppliedAt(_ *testing.T, store string, version int, at time.Time) {
	d.db.SetAppliedAt(store, version, at)
}

func TestMigrationBackendContract(t *testing.T) {
	migratetest.Run(t, migratetest.Harness{New: func(*testing.T) migratetest.Database { return newMemDatabase() }})
}

// The memory database's own failure modes, which the real drivers have no
// way to produce on demand.

func newRunner(db *memory.MigrationDatabase) *domain.Migrator {
	return domain.NewMigrator(db.Backend(), memory.NewClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)), "mem", domain.MigrateOptions{})
}

// A step applied whose reply was lost: the runner's error says it failed
// and the database holds it, so the next run finds nothing to do.
func TestMigrationApplyWithReplyLost(t *testing.T) {
	ctx := context.Background()
	db := memory.NewMigrationDatabase()
	m := newRunner(db)
	db.FailNextAfterApply(domain.Unavailable("reply lost", nil))
	_, err := m.Apply(ctx, migratetest.Synth())
	require.Error(t, err)
	assert.True(t, domain.IsRetryable(err))

	rep, err := m.Apply(ctx, migratetest.Synth())
	require.NoError(t, err)
	assert.Len(t, rep.Applied, 2, "version 1 was applied, whatever the call said; 2 and 3 follow")
}

// A call that fails before it does anything changes nothing; a done context
// is unavailable.
func TestMigrationOperationsFail(t *testing.T) {
	ctx := context.Background()
	for _, op := range []string{"Lock", "Ensure", "Rows", "Apply"} {
		db := memory.NewMigrationDatabase()
		m := newRunner(db)
		db.FailNext(op, domain.Unavailable(op+" failed", nil))
		_, err := m.Apply(ctx, migratetest.Synth())
		require.Error(t, err, op)
		assert.True(t, domain.IsRetryable(err), op)
		_, err = m.Apply(ctx, migratetest.Synth())
		require.NoError(t, err, "%s: the failure was once", op)
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	_, err := newRunner(memory.NewMigrationDatabase()).Apply(done, migratetest.Synth())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
}

// The runner hands a step the limits and the clock it was built with.
func TestMigrationStepsCarryTheLimits(t *testing.T) {
	db := memory.NewMigrationDatabase()
	m := domain.NewMigrator(db.Backend(), memory.NewClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)), "mem",
		domain.MigrateOptions{LockTimeout: 2 * time.Second, StatementTimeout: time.Minute})
	_, err := m.Apply(context.Background(), migratetest.Synth())
	require.NoError(t, err)
	for _, s := range db.Steps() {
		assert.Equal(t, 2*time.Second, s.Timeouts.Lock)
		assert.Equal(t, time.Minute, s.Timeouts.Statement)
	}

	// the defaults of §3: lock_timeout 5 s, statement_timeout 30 min
	def := memory.NewMigrationDatabase()
	_, err = newRunner(def).Apply(context.Background(), migratetest.Synth())
	require.NoError(t, err)
	for _, s := range def.Steps() {
		assert.Equal(t, 5*time.Second, s.Timeouts.Lock)
		assert.Equal(t, 30*time.Minute, s.Timeouts.Statement)
	}
}

// The bootstrap (the kernel's own SQL, until the baseline) runs under the
// lock and before the version table: a migrator the lock refuses runs none
// of it, and one that fails leaves no table and no row.
func TestMigrationBootstrapRunsUnderTheLock(t *testing.T) {
	ctx := context.Background()
	db := memory.NewMigrationDatabase()
	clock := memory.NewClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))

	ran := 0
	opts := domain.MigrateOptions{Bootstrap: func(context.Context) error { ran++; return nil }}
	release, err := db.Backend().Lock(ctx)
	require.NoError(t, err)
	_, err = domain.NewMigrator(db.Backend(), clock, "mem", opts).Apply(ctx, migratetest.Synth())
	assert.True(t, domain.HasCode(err, domain.CodeMigrateRunning), "%v", err)
	assert.Zero(t, ran, "the refused migrator bootstrapped nothing")
	release()

	failing := domain.MigrateOptions{Bootstrap: func(context.Context) error { return domain.Internal("bootstrap failed", nil) }}
	b := db.Backend()
	_, err = domain.NewMigrator(b, clock, "mem", failing).Apply(ctx, migratetest.Synth())
	require.Error(t, err)
	_, exists, err := b.Rows(ctx)
	require.NoError(t, err)
	assert.False(t, exists, "a failed bootstrap leaves no version table")
	assert.Empty(t, db.Executed())

	_, err = domain.NewMigrator(b, clock, "mem", opts).Apply(ctx, migratetest.Synth())
	require.NoError(t, err)
	assert.Equal(t, 1, ran)

	// a plan runs no bootstrap
	_, err = domain.NewMigrator(b, clock, "mem", opts).Plan(ctx, migratetest.Synth())
	require.NoError(t, err)
	assert.Equal(t, 1, ran)
}

// After a step that gave a table a column or an index the runner analyzes
// the tables it touched (design §3): the plan survey's pins are about plans
// on analyzed tables, and a freshly migrated one has none. Once per step, a
// step that touches none analyzes none, and a step that failed analyzes
// nothing.
func TestTheRunnerAnalyzesWhatAStepTouched(t *testing.T) {
	ctx := context.Background()
	db := memory.NewMigrationDatabase()
	m := domain.NewMigrator(db.Backend(), memory.NewClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)), "test", domain.MigrateOptions{})
	_, err := m.Apply(ctx, migratetest.Synth())
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"synth_item"}, {"synth_item"}}, db.Analyzed(),
		"version 2 added a column and version 3 an index; the baseline made a table and analyzed none")

	db = memory.NewMigrationDatabase()
	db.FailWhen(func(stmt string) error {
		if strings.Contains(stmt, "synth_blocker") {
			return errors.New("no such table")
		}
		return nil
	})
	m = domain.NewMigrator(db.Backend(), memory.NewClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)), "test", domain.MigrateOptions{})
	_, err = m.Apply(ctx, migratetest.SynthBlockedTx())
	require.Error(t, err)
	assert.Empty(t, db.Analyzed(), "a step that failed analyzed nothing")
}
