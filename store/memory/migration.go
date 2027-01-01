package memory

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// MigrationDatabase is an in-memory database as the migration runner sees
// it: the version table, its state table, the migration lock and the
// statements the committed steps ran (it has no tables to run them on; the
// statements are what a test reads). Backend returns a handle on it, as many
// as a test needs: two migrators of one database.
//
// It models the failures the real backends have (the contract suite's
// domain/migratetest): a step that fails midway leaves nothing of a
// transactional one and the first statements of a non-transactional one,
// FailWhen fails a statement, FailNext an operation, FailNextAfterApply a
// step that was applied and whose reply was lost, and a held lock refuses a
// second migrator.
type MigrationDatabase struct {
	mu        sync.Mutex
	locked    bool
	exists    bool
	rows      map[string]domain.MigrationRow // by store/version
	state     map[string]string
	executed  []string
	steps     []domain.MigrationStep
	analyzed  [][]string
	failWhen  func(stmt string) error
	failNext  map[string]error
	failAfter map[string]error
}

// NewMigrationDatabase is an empty database: no version table yet.
func NewMigrationDatabase() *MigrationDatabase {
	return &MigrationDatabase{rows: map[string]domain.MigrationRow{}, state: map[string]string{}, failNext: map[string]error{}, failAfter: map[string]error{}}
}

// Backend is a handle on the database.
func (d *MigrationDatabase) Backend() *MigrationBackend { return &MigrationBackend{db: d} }

// FailWhen makes every statement f names fail (nil clears it): the
// failure of a step midway.
func (d *MigrationDatabase) FailWhen(f func(stmt string) error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.failWhen = f
}

// FailNext makes the next call of op (Lock, Rows, State, Ensure, Apply) fail
// with err, once, before it does anything.
func (d *MigrationDatabase) FailNext(op string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.failNext[op] = err
}

// FailNextAfterApply makes the next Apply return err after the step was
// applied: the call's reply lost.
func (d *MigrationDatabase) FailNextAfterApply(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.failAfter["Apply"] = err
}

// Executed is every statement a committed step ran, in order.
func (d *MigrationDatabase) Executed() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.executed...)
}

// Steps is every step handed to Apply, whether it finished or not.
func (d *MigrationDatabase) Steps() []domain.MigrationStep {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]domain.MigrationStep(nil), d.steps...)
}

// DeleteRow removes a row of the version table, as a hand edit would.
func (d *MigrationDatabase) DeleteRow(store string, version int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.rows, rowKey(store, version))
}

// SetAppliedAt rewrites a row's applied_at, as a hand edit would.
func (d *MigrationDatabase) SetAppliedAt(store string, version int, at time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.rows[rowKey(store, version)]
	r.AppliedAt = at
	d.rows[rowKey(store, version)] = r
}

func rowKey(store string, version int) string { return fmt.Sprintf("%s/%d", store, version) }

// MigrationBackend is a handle on a MigrationDatabase.
type MigrationBackend struct {
	db   *MigrationDatabase
	held bool
}

var _ domain.MigrationBackend = (*MigrationBackend)(nil)

func (b *MigrationBackend) Driver() string { return domain.DriverMemory }

func (d *MigrationDatabase) take(op string) error {
	if err := d.failNext[op]; err != nil {
		delete(d.failNext, op)
		return err
	}
	return nil
}

func (b *MigrationBackend) Lock(ctx context.Context) (func(), error) {
	d := b.db
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, domain.Unavailable("migration lock", err)
	}
	if err := d.take("Lock"); err != nil {
		return nil, err
	}
	if d.locked {
		return nil, domain.MigrateRunning("memory")
	}
	d.locked, b.held = true, true
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if b.held {
			d.locked, b.held = false, false
		}
	}, nil
}

func (b *MigrationBackend) Rows(ctx context.Context) ([]domain.MigrationRow, bool, error) {
	d := b.db
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, false, domain.Unavailable("migration rows", err)
	}
	if err := d.take("Rows"); err != nil {
		return nil, false, err
	}
	if !d.exists {
		return nil, false, nil
	}
	rows := make([]domain.MigrationRow, 0, len(d.rows))
	for _, r := range d.rows {
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Store != rows[j].Store {
			return rows[i].Store < rows[j].Store
		}
		return rows[i].Version < rows[j].Version
	})
	return rows, true, nil
}

func (b *MigrationBackend) State(ctx context.Context) (map[string]string, error) {
	d := b.db
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.take("State"); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for k, v := range d.state {
		out[k] = v
	}
	return out, nil
}

// SetState writes one key of the version state (the archive write version).
func (b *MigrationBackend) SetState(ctx context.Context, key, value string) error {
	d := b.db
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("migration state", err)
	}
	if err := d.take("SetState"); err != nil {
		return err
	}
	d.state[key] = value
	return nil
}

func (b *MigrationBackend) Ensure(ctx context.Context) error {
	d := b.db
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("migration tables", err)
	}
	if err := d.take("Ensure"); err != nil {
		return err
	}
	d.exists = true
	return nil
}

func (b *MigrationBackend) Apply(ctx context.Context, step domain.MigrationStep) error {
	d := b.db
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("migration step", err)
	}
	if err := d.take("Apply"); err != nil {
		return err
	}
	d.steps = append(d.steps, step)
	if !d.exists {
		return domain.Internal("memory migration: no version table (Ensure was not called)", nil)
	}
	key := rowKey(step.Row.Store, step.Row.Version)
	run := func(stmt string, into *[]string) error {
		if d.failWhen != nil {
			if err := d.failWhen(stmt); err != nil {
				return err
			}
		}
		*into = append(*into, stmt)
		return nil
	}
	if step.Migration.NonTransactional {
		if _, ok := d.rows[key]; !ok {
			unfinished := step.Row
			unfinished.AppliedAt = time.Time{}
			d.rows[key] = unfinished
		}
		for _, stmt := range domain.SplitStatements(step.SQL) {
			// each statement is its own commit
			if err := run(stmt, &d.executed); err != nil {
				return err
			}
		}
		done := step.Row
		done.AppliedAt = step.Now()
		d.rows[key] = done
		d.noteRelease(done)
	} else {
		if _, ok := d.rows[key]; ok {
			return domain.MigrateRunning("the version is already recorded")
		}
		var staged []string
		for _, stmt := range domain.SplitStatements(step.SQL) {
			if err := run(stmt, &staged); err != nil {
				return err
			}
		}
		if step.Migration.Data != nil {
			if err := step.Migration.Data(ctx, &memTx{d: d, staged: &staged}); err != nil {
				return err
			}
		}
		d.executed = append(d.executed, staged...)
		d.rows[key] = step.Row
		d.noteRelease(step.Row)
	}
	if err := d.failAfter["Apply"]; err != nil {
		delete(d.failAfter, "Apply")
		return err
	}
	return nil
}

var _ domain.MigrationBackfillBackend = (*MigrationBackend)(nil)

// BeginBackfill records a data step in batches as begun: its unfinished row,
// kept if one is there.
func (b *MigrationBackend) BeginBackfill(ctx context.Context, step domain.MigrationStep) error {
	d := b.db
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("migration step", err)
	}
	if err := d.take("BeginBackfill"); err != nil {
		return err
	}
	key := rowKey(step.Row.Store, step.Row.Version)
	if _, ok := d.rows[key]; !ok {
		unfinished := step.Row
		unfinished.AppliedAt = time.Time{}
		d.rows[key] = unfinished
	}
	return nil
}

// FinishBackfill records the step as finished.
func (b *MigrationBackend) FinishBackfill(ctx context.Context, step domain.MigrationStep) error {
	d := b.db
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("migration step", err)
	}
	if err := d.take("FinishBackfill"); err != nil {
		return err
	}
	done := step.Row
	done.AppliedAt = step.Now()
	d.rows[rowKey(done.Store, done.Version)] = done
	d.noteRelease(done)
	return nil
}

func (d *MigrationDatabase) noteRelease(r domain.MigrationRow) {
	if r.Release != "" {
		d.state[domain.MigrationStateRelease] = r.Release
	}
}

// memTx is the transaction a data step sees: its statements are staged with
// the step's and committed with it.
type memTx struct {
	d      *MigrationDatabase
	staged *[]string
}

func (*memTx) Driver() string { return domain.DriverMemory }

func (t *memTx) Exec(_ context.Context, sql string) error {
	for _, stmt := range domain.SplitStatements(sql) {
		if t.d.failWhen != nil {
			if err := t.d.failWhen(stmt); err != nil {
				return err
			}
		}
		*t.staged = append(*t.staged, stmt)
	}
	return nil
}

var _ domain.MigrationAnalyzer = (*MigrationBackend)(nil)

// Analyze records the call: the tables the runner analyzed after a step.
func (b *MigrationBackend) Analyze(ctx context.Context, tables []string) error {
	d := b.db
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("analyze", err)
	}
	if err := d.take("Analyze"); err != nil {
		return err
	}
	d.analyzed = append(d.analyzed, append([]string(nil), tables...))
	return nil
}

// Analyzed is the tables of each Analyze call, in order.
func (d *MigrationDatabase) Analyzed() [][]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([][]string(nil), d.analyzed...)
}
