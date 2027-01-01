package memory_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/store/memory"
)

// The data steps of docs/2026-12-29-design-migrations.md §7 (wave M7), proved
// on the runner over the memory backend: the refusals of a sealed table
// without keys, and a step that is killed and resumed. The step's "rows" are
// a table of the test's own, so the proof is of the runner's cursor, lease and
// row, not of SQL; the real databases' proofs are the root package's.

// rows is the table a step works: each row is done once the step has changed it.
type rows struct {
	n       int
	done    map[int]bool
	changed int // rows changed, counted once each: a re-read of a done row changes nothing
	batches int
	// failAt is the batch (from 1) that writes its first row and is then
	// killed; 0 for none.
	failAt int
}

func newRows(n int) *rows { return &rows{n: n, done: map[int]bool{}} }

func (r *rows) step(sealed ...string) *domain.Backfill {
	return &domain.Backfill{Sealed: sealed, Step: func(_ context.Context, b *domain.BackfillBatch) error {
		r.batches++
		after := 0
		if b.Cursor != "" {
			after, _ = strconv.Atoi(b.Cursor)
		}
		read := 0
		for id := after + 1; id <= r.n && read < b.Budget; id++ {
			read++
			if !r.done[id] {
				r.done[id] = true
				r.changed++
			}
			b.Next = strconv.Itoa(id)
			if r.failAt == r.batches && read == 1 {
				r.failAt = 0
				return errors.New("killed mid-batch")
			}
		}
		b.Read, b.Done = read, read < b.Budget
		return nil
	}}
}

func historyWith(bf *domain.Backfill) []domain.Migration {
	ms := migratetest.Synth()[:2]
	return append(ms, domain.Migration{Store: migratetest.SynthStore, Version: 3, Name: "fill", Kind: domain.MigrationData, Release: "v0.0.2", Floor: "v0.0.1",
		SQL:      map[string]string{domain.DriverSQLite: "-- a backfill\n", domain.DriverPostgres: "-- a backfill\n", domain.DriverMemory: "-- a backfill\n"},
		Backfill: bf})
}

type keyless struct{ domain.ContentCipher }

func runner(t *testing.T, db *memory.MigrationDatabase, clock domain.Clock, svc domain.BackfillServices, lease time.Duration) *domain.Migrator {
	t.Helper()
	return domain.NewMigrator(db.Backend(), clock, "test-binary", domain.MigrateOptions{
		BackfillBudget: 3, BackfillLease: lease,
		Backfill: func(context.Context) (domain.BackfillServices, error) { return svc, nil },
	})
}

// A data step on a sealed table, on a database that seals its content, with no
// key source, is refused before any step of the run is applied, naming the
// step: the run is told to give it the root key.
func TestABackfillOnASealedTableWithoutKeysIsRefused(t *testing.T) {
	ctx := context.Background()
	tb := newRows(5)
	db := memory.NewMigrationDatabase()
	m := runner(t, db, migratetest.NewClock(), domain.BackfillServices{Register: migratetest.NewMemRegister(), Sealed: true, Node: "n1"}, 0)
	_, err := m.Apply(ctx, historyWith(tb.step("session")))
	require.Error(t, err)
	require.True(t, domain.HasCode(err, domain.CodeMigrateNeedsKeys), "%v", err)
	assert.Contains(t, err.Error(), "fill", "it names the step")
	assert.Contains(t, err.Error(), "session", "and the table")
	assert.Contains(t, err.Error(), "--master-key-ref", "and what to give")
	assert.Zero(t, tb.batches, "no batch ran")
	rows, _, err := db.Backend().Rows(ctx)
	require.NoError(t, err)
	assert.Empty(t, rows, "nothing of the run was applied, the steps before the data step included")
}

// Without the refusal's cause the same step runs: on a database that seals
// nothing, with keys given, and a step that names no sealed table on a
// sealed database with none.
func TestABackfillRunsWhereItNeedsNoKeys(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		svc    domain.BackfillServices
		sealed []string
	}{
		"a database that seals nothing": {domain.BackfillServices{Sealed: false}, []string{"session"}},
		"keys given":                    {domain.BackfillServices{Sealed: true, Cipher: keyless{}}, []string{"session"}},
		"no sealed table named":         {domain.BackfillServices{Sealed: true}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			tb := newRows(5)
			c.svc.Register, c.svc.Node = migratetest.NewMemRegister(), "n1"
			rep, err := runner(t, memory.NewMigrationDatabase(), migratetest.NewClock(), c.svc, 0).Apply(ctx, historyWith(tb.step(c.sealed...)))
			require.NoError(t, err)
			assert.Len(t, rep.Applied, 3)
			assert.Equal(t, 5, tb.changed)
		})
	}
}

// A step killed in the middle of a batch is resumed by the next run at the
// cursor of the last batch that was saved, and the table ends as it would
// have had the step run alone.
func TestABackfillKilledMidBatchResumes(t *testing.T) {
	ctx := context.Background()
	const n = 8
	alone := newRows(n)
	_, err := runner(t, memory.NewMigrationDatabase(), migratetest.NewClock(), domain.BackfillServices{Register: migratetest.NewMemRegister(), Node: "n1"}, 0).Apply(ctx, historyWith(alone.step()))
	require.NoError(t, err)
	require.Equal(t, n, alone.changed)

	tb := newRows(n)
	tb.failAt = 2 // the second batch writes row 4 and dies
	db := memory.NewMigrationDatabase()
	reg := migratetest.NewMemRegister()
	svc := domain.BackfillServices{Register: reg, Node: "n1"}
	clock := migratetest.NewClock()
	_, err = runner(t, db, clock, svc, 0).Apply(ctx, historyWith(tb.step()))
	require.ErrorContains(t, err, "killed mid-batch")
	assert.True(t, tb.done[4] && !tb.done[5], "the killed batch wrote its first row and no more")

	rowsNow, _, err := db.Backend().Rows(ctx)
	require.NoError(t, err)
	require.Len(t, rowsNow, 3)
	assert.False(t, rowsNow[2].Applied(), "the step's row is unfinished until its cursor reaches the end")
	raw, ok := reg.Value(domain.MigrationJobName(migratetest.SynthStore, 3))
	require.True(t, ok, "the job is kept")
	var job domain.MigrationJob
	require.NoError(t, json.Unmarshal([]byte(raw), &job))
	assert.Equal(t, "3", job.Cursor, "at the end of the batch that was saved")
	assert.Empty(t, job.Holder, "the lease of a step that failed is given back")

	// the database says so to a node
	_, err = runner(t, db, clock, svc, 0).Plan(ctx, historyWith(tb.step()))
	require.NoError(t, err)

	rep, err := runner(t, db, clock, svc, 0).Apply(ctx, historyWith(tb.step()))
	require.NoError(t, err)
	assert.Len(t, rep.Applied, 1, "the resumed step is the one applied")
	assert.Equal(t, alone.done, tb.done, "the same rows as a run that was never killed")
	assert.Equal(t, n, tb.changed, "each row changed once: the batch that was done again left its first row as it was")
	_, ok = reg.Value(domain.MigrationJobName(migratetest.SynthStore, 3))
	assert.False(t, ok, "a finished step leaves no job")
	rowsNow, _, err = db.Backend().Rows(ctx)
	require.NoError(t, err)
	assert.True(t, rowsNow[2].Applied())
}

// A cursor that was not saved (the register failed after the batch wrote its
// rows) is a batch done again: the same rows again.
func TestABackfillWhoseCursorWasNotSavedDoesTheBatchAgain(t *testing.T) {
	ctx := context.Background()
	tb := newRows(7)
	db := memory.NewMigrationDatabase()
	reg := migratetest.NewMemRegister()
	svc := domain.BackfillServices{Register: reg, Node: "n1"}
	// puts: the lease, then one per batch; the second batch's is lost
	reg.FailNext("Put", 3, errors.New("the register went away"))
	_, err := runner(t, db, migratetest.NewClock(), svc, 0).Apply(ctx, historyWith(tb.step()))
	require.ErrorContains(t, err, "the register went away")
	assert.Equal(t, 6, tb.changed, "two batches wrote their rows")

	rep, err := runner(t, db, migratetest.NewClock(), svc, 0).Apply(ctx, historyWith(tb.step()))
	require.NoError(t, err)
	assert.Len(t, rep.Applied, 1)
	assert.Equal(t, 7, tb.changed)
	assert.Len(t, tb.done, 7)
}

// A migrator that was killed leaves its lease: the next run is refused until
// the lease lapses, and then resumes at the cursor.
func TestABackfillsLeaseHoldsUntilItLapses(t *testing.T) {
	ctx := context.Background()
	tb := newRows(8)
	tb.failAt = 2
	db := memory.NewMigrationDatabase()
	reg := migratetest.NewMemRegister()
	clock := migratetest.NewClock()
	svc := domain.BackfillServices{Register: reg, Node: "n1"}
	// the release after the failed step is lost too: the lease is left as a killed process leaves it
	reg.FailNext("Put", 3, errors.New("killed"))
	_, err := runner(t, db, clock, svc, time.Minute).Apply(ctx, historyWith(tb.step()))
	require.Error(t, err)

	svc2 := domain.BackfillServices{Register: reg, Node: "n2"}
	_, err = runner(t, db, clock, svc2, time.Minute).Apply(ctx, historyWith(tb.step()))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateRunning), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	assert.Contains(t, err.Error(), "n1", "it names who holds it")

	clock.Advance(2 * time.Minute)
	_, err = runner(t, db, clock, svc2, time.Minute).Apply(ctx, historyWith(tb.step()))
	require.NoError(t, err)
	assert.Len(t, tb.done, 8)
}

// A step whose job another run holds live is refused, and one whose record
// another run changed under it (the compare-and-set lost) stops.
func TestABackfillRefusesAJobAnotherRunHolds(t *testing.T) {
	ctx := context.Background()
	tb := newRows(4)
	reg := migratetest.NewMemRegister()
	clock := migratetest.NewClock()
	held := domain.MigrationJob{Store: migratetest.SynthStore, Version: 3, Name: "fill", Cursor: "1", Holder: "other/1", LeaseUntil: clock.Now().Add(time.Hour)}
	b, _ := json.Marshal(held)
	require.NoError(t, reg.Put(ctx, domain.MigrationJobName(migratetest.SynthStore, 3), string(b), 0))
	_, err := runner(t, memory.NewMigrationDatabase(), clock, domain.BackfillServices{Register: reg, Node: "n1"}, 0).Apply(ctx, historyWith(tb.step()))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateRunning), "%v", err)
	assert.Zero(t, tb.batches)
}

func TestABackfillIsValidated(t *testing.T) {
	ok := historyWith(newRows(1).step())
	require.NoError(t, domain.ValidateMigrations(ok))
	for name, edit := range map[string]func(m *domain.Migration){
		"no step":           func(m *domain.Migration) { m.Backfill.Step = nil },
		"non-transactional": func(m *domain.Migration) { m.NonTransactional = true },
		"with a data step":  func(m *domain.Migration) { m.Data = func(context.Context, domain.MigrationTx) error { return nil } },
		"with SQL":          func(m *domain.Migration) { m.SQL[domain.DriverSQLite] = "UPDATE synth_item SET body = 'x'" },
		"an empty sealed":   func(m *domain.Migration) { m.Backfill.Sealed = []string{" "} },
	} {
		ms := historyWith(newRows(1).step())
		edit(&ms[2])
		assert.Error(t, domain.ValidateMigrations(ms), name)
	}
	// the tables a step may read sealed are in its checksum, its code is not
	a, b := historyWith(newRows(1).step("session")), historyWith(newRows(1).step("session", "agent"))
	assert.NotEqual(t, a[2].Checksum(), b[2].Checksum())
	assert.Equal(t, historyWith(newRows(1).step())[2].Checksum(), historyWith(newRows(9).step())[2].Checksum())
}
