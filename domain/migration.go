package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The production migration path (docs/2026-12-29-design-migrations.md): a
// store's schema has a version, a database says which version of each
// store it holds (the table arbor_migration), and a runner brings a
// database up to the binary's by applying the migrations it lacks. Up only
// (M-D3), one version per store (M-D1), our own runner (M-D2). Wave M1
// builds the runner and the table over a synthetic history; no real store
// exports a migration yet.

const (
	// CodeSchemaBehind is a database whose version of a store is below the
	// binary's: `arbor admin migrate` brings it up. Also a database with a
	// non-transactional step unfinished.
	CodeSchemaBehind = "conflict.schema_behind"
	// CodeSchemaAhead is a database whose version of a store is above the
	// binary's: it needs a newer binary.
	CodeSchemaAhead = "conflict.schema_ahead"
	// CodeSchemaUnversioned is a database that has tables and no
	// arbor_migration: it predates the migration path.
	CodeSchemaUnversioned = "conflict.schema_unversioned"
	// CodeSchemaDiverged is a database whose history is not the binary's:
	// a migration applied with another checksum or name, a gap in the
	// versions, a version applied before the one under it.
	CodeSchemaDiverged = "conflict.schema_diverged"
	// CodeMigrateRunning is a migration refused because another migrator
	// (or, on SQLite, a node) holds the database's migration lock.
	CodeMigrateRunning = "conflict.migrate_running"
	// CodeMigrateNoSpace is a SQLite migration refused before its first
	// step because the disk beside the file lacks the room for the backup
	// the run writes first (wave M5); --no-backup --yes waives the backup.
	CodeMigrateNoSpace = "limit.migrate_backup_space"
)

// Drivers a migration's SQL is written for. Every SQL store has both and a
// migration with one missing is invalid; DriverMemory is the in-memory
// backend's, used by tests only.
const (
	DriverSQLite   = "sqlite"
	DriverPostgres = "postgres"
	DriverMemory   = "memory"
)

// MigrationKind says what a migration does to the schema, and so its floor
// (design §6). M1 records it; the rules that read it are M4 and M6.
type MigrationKind string

const (
	MigrationBaseline MigrationKind = "baseline"
	MigrationExpand   MigrationKind = "expand"
	MigrationContract MigrationKind = "contract"
	MigrationData     MigrationKind = "data"
)

// Migration is one numbered, immutable step of one store's history.
type Migration struct {
	// Store names the store (the names schemaStores uses); Version is the
	// step's number in that store, from 1.
	Store   string
	Version int
	Name    string
	Kind    MigrationKind
	// Floor is the oldest schema release whose binary still works on a
	// database holding this migration; Release the schema release that
	// introduced it. Both are the release's tag, empty before the first.
	Floor   string
	Release string
	// SQL is the step's text by driver (DriverSQLite and DriverPostgres are
	// required). It runs in one transaction unless NonTransactional.
	SQL map[string]string
	// Data is a step that SQL cannot make; it runs in the SQL's
	// transaction, after the SQL. Not with NonTransactional.
	Data func(ctx context.Context, tx MigrationTx) error
	// Backfill is a data step that works in batches, resumable by a cursor
	// kept in the secret plane, through the run's key source where it touches
	// a sealed table (design §7). It is the whole of its migration: its SQL
	// holds no statement (the DDL it needs is an earlier expand step's), and
	// it is neither NonTransactional nor beside a Data step. Its row is
	// written unfinished before the first batch and finished after the last.
	Backfill *Backfill
	// NonTransactional is a step that cannot run in a transaction (CREATE
	// INDEX CONCURRENTLY). It must be idempotent: it is recorded unfinished
	// before it runs, and the next migrate runs it again.
	NonTransactional bool
	// ArchiveWrite, when set, is the archive format version the nodes write
	// once this migration is applied (design §9): an expand of the release that
	// bumps the format keeps the previous version, and the next release's
	// contract names the new one. The runner keeps the newest applied one in
	// arbor_migration_state (MigrationStateArchiveWrite); it is in the SQL's
	// header (`-- archive-write: 24`), so the checksum covers it.
	ArchiveWrite int
}

// MigrationTx is what a Data step may do to the database it runs in.
type MigrationTx interface {
	// Driver is the database's driver (DriverSQLite, DriverPostgres), so a
	// data step shared by both can do what only one needs (a table rebuild
	// is SQLite's).
	Driver() string
	// Exec runs one statement or several, with no arguments.
	Exec(ctx context.Context, sql string) error
}

// Checksum is the SHA-256 (hex) of the migration's content: its SQL for
// every driver, in driver order, and whether it is transactional. It is what
// a database records and a binary compares, so an edited migration is
// refused.
func (m Migration) Checksum() string {
	h := sha256.New()
	drivers := make([]string, 0, len(m.SQL))
	for d := range m.SQL {
		drivers = append(drivers, d)
	}
	sort.Strings(drivers)
	for _, d := range drivers {
		fmt.Fprintf(h, "%s\x00%d\x00%s\x00", d, len(m.SQL[d]), m.SQL[d])
	}
	fmt.Fprintf(h, "nontx=%t", m.NonTransactional)
	if m.Backfill != nil {
		// a Go step's code is not in its checksum; the tables it may read
		// sealed are, so a reviewed step cannot widen them unseen
		sealed := append([]string(nil), m.Backfill.Sealed...)
		sort.Strings(sealed)
		fmt.Fprintf(h, "backfill=%s", strings.Join(sealed, ","))
	}
	if m.ArchiveWrite != 0 {
		fmt.Fprintf(h, "archive-write=%d", m.ArchiveWrite)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ValidateMigrations checks a binary's whole list: each store's versions
// are 1, 2, 3 … in that order in the list (a gap, a repeat or a reordering
// is refused), the names and kinds are set, both drivers' SQL is present,
// and a non-transactional step carries no Data. A failure is an internal
// error: it is a defect of the binary, not of a database.
func ValidateMigrations(ms []Migration) error {
	next := map[string]int{}
	for _, m := range ms {
		if m.Store == "" || m.Name == "" {
			return Internal(fmt.Sprintf("migration %s/%d: a store and a name are required", m.Store, m.Version), nil)
		}
		want := next[m.Store] + 1
		if m.Version != want {
			return Internal(fmt.Sprintf("migration history of %s: version %d follows version %d (expected %d): a gap, a repeat or a reordering", m.Store, m.Version, want-1, want), nil)
		}
		next[m.Store] = want
		switch m.Kind {
		case MigrationBaseline, MigrationExpand, MigrationContract, MigrationData:
		default:
			return Internal(fmt.Sprintf("migration %s/%d: unknown kind %q", m.Store, m.Version, m.Kind), nil)
		}
		for _, d := range []string{DriverSQLite, DriverPostgres} {
			if _, ok := m.SQL[d]; !ok {
				return Internal(fmt.Sprintf("migration %s/%d (%s): no %s SQL; both drivers are required", m.Store, m.Version, m.Name, d), nil)
			}
		}
		empty, statements := true, false
		for _, s := range m.SQL {
			if strings.TrimSpace(s) != "" {
				empty = false
			}
			if len(SplitStatements(s)) > 0 {
				statements = true
			}
		}
		if m.Backfill != nil {
			if m.Backfill.Step == nil {
				return Internal(fmt.Sprintf("migration %s/%d (%s): a backfill has no step", m.Store, m.Version, m.Name), nil)
			}
			if m.NonTransactional || m.Data != nil || statements {
				return Internal(fmt.Sprintf("migration %s/%d (%s): a backfill is the whole of its migration: no SQL statement, no data step, not non-transactional (its DDL is an earlier expand step's)", m.Store, m.Version, m.Name), nil)
			}
			for _, t := range m.Backfill.Sealed {
				if strings.TrimSpace(t) == "" {
					return Internal(fmt.Sprintf("migration %s/%d (%s): a backfill names an empty sealed table", m.Store, m.Version, m.Name), nil)
				}
			}
			continue
		}
		if empty && m.Data == nil {
			return Internal(fmt.Sprintf("migration %s/%d (%s): no SQL and no data step", m.Store, m.Version, m.Name), nil)
		}
		if m.NonTransactional && m.Data != nil {
			return Internal(fmt.Sprintf("migration %s/%d (%s): a non-transactional step has no data step", m.Store, m.Version, m.Name), nil)
		}
	}
	return nil
}

// MigrationRow is one row of arbor_migration: a migration a database has
// begun or applied.
type MigrationRow struct {
	Store     string
	Version   int
	Name      string
	Checksum  string
	Kind      MigrationKind
	Floor     string
	Release   string
	StartedAt time.Time
	// AppliedAt is zero while a non-transactional step is unfinished.
	AppliedAt time.Time
	// Binary is the version string of the binary that applied it.
	Binary string
}

// Applied reports whether the migration finished.
func (r MigrationRow) Applied() bool { return !r.AppliedAt.IsZero() }

// MigrationStateRelease is the arbor_migration_state key that holds the
// schema release of the last migration applied.
const MigrationStateRelease = "schema_release"

// MigrationTimeouts are the limits a Postgres step runs under, so that a
// migration waiting behind a long transaction fails instead of queueing
// every writer behind its ACCESS EXCLUSIVE request.
type MigrationTimeouts struct {
	Lock      time.Duration
	Statement time.Duration
}

// MigrationStep is one migration for a backend to apply: its text for the
// backend's driver, and the row to write when it finishes.
type MigrationStep struct {
	Migration Migration
	SQL       string
	// Row is written with AppliedAt set when the step finishes (in the
	// step's transaction, or after the last statement of a non-transactional
	// one). A non-transactional step's row is written first, unfinished
	// (StartedAt set, AppliedAt zero), unless one is there already.
	Row      MigrationRow
	Timeouts MigrationTimeouts
	// Now reads the clock for AppliedAt of a non-transactional step.
	Now func() time.Time
}

// MigrationBackend is a database's side of the runner: where the version
// table is, how the lock is held and how one step is applied. Memory,
// SQLite and Postgres implement it, and domain/migratetest is its contract
// suite.
type MigrationBackend interface {
	Driver() string
	// Lock takes the database's migration lock, held until release: a
	// lock another migrator holds (on SQLite, a node holding the file) is
	// refused with MigrateRunning, never waited for.
	Lock(ctx context.Context) (release func(), err error)
	// Rows reads arbor_migration. exists is false (and nothing is written)
	// when the table is not there.
	Rows(ctx context.Context) (rows []MigrationRow, exists bool, err error)
	// State reads arbor_migration_state, empty when the table is not there.
	State(ctx context.Context) (map[string]string, error)
	// Ensure creates arbor_migration and arbor_migration_state if absent.
	Ensure(ctx context.Context) error
	// Apply runs one step. A transactional step is the SQL, the data step
	// and the row (and the state's schema_release when the row has a
	// release) in one transaction, so a failure leaves nothing. A
	// non-transactional step is the unfinished row, then each statement,
	// then the finished row.
	Apply(ctx context.Context, step MigrationStep) error
}

// StorePlan is what one store lacks.
type StorePlan struct {
	Store   string
	Current int
	Head    int
	// Steps are the migrations to apply, in order. The first is a resume
	// when Resume is set: a non-transactional step the database began and
	// did not finish.
	Steps  []Migration
	Resume bool
	// Ahead is a store whose database is above the binary's version and
	// within its floor (Open only; Floor is the highest floor it records).
	Ahead bool
	Floor string
	// Deferred are the steps left for a run that asks for contract steps
	// (--contract): the store's steps from its first contract step on. On
	// Open, a store whose every missing step is a contract step is not
	// behind: the binary does not use what the step removes, and the steps
	// are ContractPending.
	Deferred        []Migration
	ContractPending bool
}

// MigrationPlan is what Apply would do.
type MigrationPlan struct {
	Driver string
	Stores []StorePlan
}

// HasDeferred reports whether a contract step waits for --contract.
func (p *MigrationPlan) HasDeferred() bool {
	for _, s := range p.Stores {
		if len(s.Deferred) > 0 {
			return true
		}
	}
	return false
}

// Empty reports whether nothing is to be applied.
func (p *MigrationPlan) Empty() bool {
	for _, s := range p.Stores {
		if len(s.Steps) > 0 {
			return false
		}
	}
	return true
}

// Text is the plan as the operator reads it: each store, found and wanted,
// each step with its kind and its SQL.
func (p *MigrationPlan) Text() string {
	var b strings.Builder
	for _, s := range p.Stores {
		fmt.Fprintf(&b, "%s: version %d, binary has %d\n", s.Store, s.Current, s.Head)
		for i, m := range s.Steps {
			verb := "apply"
			if i == 0 && s.Resume {
				verb = "resume"
			}
			fmt.Fprintf(&b, "  %s %d %s (%s)\n", verb, m.Version, m.Name, m.Kind)
			if m.SQL[p.Driver] != "" {
				for _, line := range strings.Split(strings.TrimRight(m.SQL[p.Driver], "\n"), "\n") {
					b.WriteString("    " + line + "\n")
				}
			}
		}
		for _, m := range s.Deferred {
			fmt.Fprintf(&b, "  deferred %d %s (%s): needs --contract, and every node on the release it names\n", m.Version, m.Name, m.Kind)
			if m.SQL[p.Driver] != "" {
				for _, line := range strings.Split(strings.TrimRight(m.SQL[p.Driver], "\n"), "\n") {
					b.WriteString("    " + line + "\n")
				}
			}
		}
	}
	return b.String()
}

// MigrationReport is what Apply did: the steps it finished, in order, and
// the plan it ended with.
type MigrationReport struct {
	// Backup is the file a SQLite run copied the database to before its
	// first step ("" when it made none: nothing to apply, a database the run
	// created, --no-backup, Postgres).
	Backup  string
	Applied []MigrationRow
	// Stores is what the database holds after the run, store by store.
	Stores []StoreVersion
	// Deferred are the contract steps the run left for --contract.
	Deferred []MigrationRow
}

// PlanStepView is one migration of a plan as `arbor admin migrate --plan
// --json` prints it.
type PlanStepView struct {
	Version int           `json:"version"`
	Name    string        `json:"name"`
	Kind    MigrationKind `json:"kind"`
	Release string        `json:"release,omitempty"`
	Floor   string        `json:"floor,omitempty"`
	Resume  bool          `json:"resume,omitempty"`
	// Deferred is a contract step a run without --contract leaves.
	Deferred bool `json:"deferred,omitempty"`
	// SQL is the step's text for the database's driver.
	SQL              string `json:"sql"`
	NonTransactional bool   `json:"non_transactional,omitempty"`
	DataStep         bool   `json:"data_step,omitempty"`
	// SealedTables are the tables a data step may read sealed (its key
	// source is the run's).
	SealedTables []string `json:"sealed_tables,omitempty"`
}

// PlanStoreView is one store of a plan.
type PlanStoreView struct {
	Store  string         `json:"store"`
	Found  int            `json:"found"`
	Wanted int            `json:"wanted"`
	Ahead  bool           `json:"ahead,omitempty"`
	Steps  []PlanStepView `json:"steps"`
}

// PlanView is `--plan --json`'s body.
type PlanView struct {
	Driver string          `json:"driver"`
	Empty  bool            `json:"empty"`
	Stores []PlanStoreView `json:"stores"`
}

// View is the plan as a body to print: no function, no other driver's SQL.
func (p *MigrationPlan) View() PlanView {
	v := PlanView{Driver: p.Driver, Empty: p.Empty(), Stores: []PlanStoreView{}}
	for _, s := range p.Stores {
		sv := PlanStoreView{Store: s.Store, Found: s.Current, Wanted: s.Head, Ahead: s.Ahead, Steps: []PlanStepView{}}
		for i, m := range s.Steps {
			sv.Steps = append(sv.Steps, PlanStepView{Version: m.Version, Name: m.Name, Kind: m.Kind, Release: m.Release, Floor: m.Floor, Resume: i == 0 && s.Resume,
				SQL: m.SQL[p.Driver], NonTransactional: m.NonTransactional, DataStep: m.Data != nil || m.Backfill != nil, SealedTables: backfillSealed(m)})
		}
		for _, m := range s.Deferred {
			sv.Steps = append(sv.Steps, PlanStepView{Version: m.Version, Name: m.Name, Kind: m.Kind, Release: m.Release, Floor: m.Floor, Deferred: true,
				SQL: m.SQL[p.Driver], NonTransactional: m.NonTransactional, DataStep: m.Data != nil || m.Backfill != nil, SealedTables: backfillSealed(m)})
		}
		v.Stores = append(v.Stores, sv)
	}
	return v
}

// AppliedView is one migration a run finished, for `migrate --json`.
type AppliedView struct {
	Store   string        `json:"store"`
	Version int           `json:"version"`
	Name    string        `json:"name"`
	Kind    MigrationKind `json:"kind"`
}

// ReportView is `arbor admin migrate --json`'s body: what the run applied
// and what the database holds after it.
type ReportView struct {
	Applied []AppliedView  `json:"applied"`
	Stores  []StoreVersion `json:"stores"`
	// Backup is the file the database was copied to before the first step.
	Backup string `json:"backup,omitempty"`
	// Deferred are the contract steps the run left: they wait for --contract.
	Deferred []AppliedView `json:"deferred,omitempty"`
}

// View is the report as a body to print.
func (r *MigrationReport) View() ReportView {
	v := ReportView{Applied: []AppliedView{}, Stores: r.Stores, Backup: r.Backup}
	if v.Stores == nil {
		v.Stores = []StoreVersion{}
	}
	for _, a := range r.Applied {
		v.Applied = append(v.Applied, AppliedView{Store: a.Store, Version: a.Version, Name: a.Name, Kind: a.Kind})
	}
	for _, a := range r.Deferred {
		v.Deferred = append(v.Deferred, AppliedView{Store: a.Store, Version: a.Version, Name: a.Name, Kind: a.Kind})
	}
	return v
}

// Text is the report as the operator reads it.
func (r *MigrationReport) Text() string {
	var b strings.Builder
	if r.Backup != "" {
		fmt.Fprintf(&b, "backup: %s\n", r.Backup)
		fmt.Fprintf(&b, "to undo the run: stop the node, remove the database's -wal and -shm files, and copy the backup over the database (cp %s <the database>)\n", r.Backup)
	}
	if len(r.Applied) == 0 {
		b.WriteString("nothing to apply\n")
	}
	for _, a := range r.Applied {
		fmt.Fprintf(&b, "applied %s %d %s (%s)\n", a.Store, a.Version, a.Name, a.Kind)
	}
	for _, a := range r.Deferred {
		fmt.Fprintf(&b, "deferred %s %d %s (%s): run again with --contract once every node is on the release it names (arbor admin migrate --plan)\n", a.Store, a.Version, a.Name, a.Kind)
	}
	for _, s := range r.Stores {
		fmt.Fprintf(&b, "%s: version %d\n", s.Store, s.Found)
	}
	return b.String()
}

// MigrateOptions are the runner's limits.
type MigrateOptions struct {
	// LockTimeout and StatementTimeout are the Postgres limits of a step
	// (§3): 5 s and 30 min by default.
	LockTimeout      time.Duration
	StatementTimeout time.Duration
	// Bootstrap, when set, runs under the lock before the version table is
	// made: the kernel's own SQL, which is still applied the way it always
	// was until the baseline (design wave M8). A failure stops the run with
	// nothing recorded. Plan never runs it.
	Bootstrap func(ctx context.Context) error
	// Chain lets a run apply the migrations of releases more than one past
	// the database's (design §8, M-D4): SQLite's, where there is no fleet,
	// and --offline. Without it a plan that skips a release is refused
	// (conflict.migrate_skips_release).
	Chain bool
	// Offline is --offline: the chain on a stopped fleet. It implies Chain
	// and is accepted only while Nodes lists no node.
	Offline bool
	// AllowContract is --contract: a contract step is applied, when no node
	// registered by Nodes is older than its floor. Without it a store's steps
	// stop before its first contract step and the rest are deferred.
	AllowContract bool
	// Nodes lists the nodes registered on the database (the fleet's
	// reflection, a Postgres connection's application name); nil where no
	// node can be running beside the migrator (SQLite holds the file's lock).
	Nodes NodeSource
	// Backfill hands the data steps their services (the database, the
	// register of their jobs, the key source's cipher) once a run has a data
	// step to apply; nil where the run has none (a plan builds nothing).
	// BackfillBudget is the most rows a batch reads (500 by default) and
	// BackfillLease how long a batch holds its job (2 minutes, renewed at
	// each batch).
	Backfill       func(ctx context.Context) (BackfillServices, error)
	BackfillBudget int
	BackfillLease  time.Duration
}

func (o MigrateOptions) withDefaults() MigrateOptions {
	if o.Offline {
		o.Chain = true
	}
	if o.LockTimeout <= 0 {
		o.LockTimeout = 5 * time.Second
	}
	if o.StatementTimeout <= 0 {
		o.StatementTimeout = 30 * time.Minute
	}
	if o.BackfillBudget <= 0 {
		o.BackfillBudget = 500
	}
	if o.BackfillLease <= 0 {
		o.BackfillLease = 2 * time.Minute
	}
	return o
}

// Migrator is the runner: it reads what a database holds, refuses what it
// must, and applies what is missing, store by store, version by version.
type Migrator struct {
	backend MigrationBackend
	clock   Clock
	binary  string
	opts    MigrateOptions
}

// NewMigrator builds a runner over a backend. binary is the version string
// of the running binary, recorded on each row it applies.
func NewMigrator(b MigrationBackend, clock Clock, binary string, opts MigrateOptions) *Migrator {
	return &Migrator{backend: b, clock: clock, binary: binary, opts: opts.withDefaults()}
}

// Plan says what Apply would do to the database, and writes nothing (it
// takes no lock and does not create the version table). It refuses what
// Apply refuses: a database ahead of the binary and one whose history is
// not the binary's.
func (m *Migrator) Plan(ctx context.Context, ms []Migration) (*MigrationPlan, error) {
	if err := ValidateMigrations(ms); err != nil {
		return nil, err
	}
	rows, _, err := m.backend.Rows(ctx)
	if err != nil {
		return nil, err
	}
	return m.runPlan(ctx, ms, rows)
}

// runPlan is plan as Plan and Apply take it: the database's history judged,
// the releases' adjacency kept (unless the run chains) and the contract gate
// applied. Both refuse what the other refuses.
func (m *Migrator) runPlan(ctx context.Context, ms []Migration, rows []MigrationRow) (*MigrationPlan, error) {
	p, err := m.plan(ms, rows, false)
	if err != nil {
		return nil, err
	}
	rel := ReleasesOf(ms)
	if err := m.gate(ctx, rel, rows, p); err != nil {
		return nil, err
	}
	return p, nil
}

// Check is nil when the database holds the binary's version of every store,
// and conflict.schema_behind (naming the first store behind, or the
// unfinished step) otherwise; ahead and diverged as Plan.
func (m *Migrator) Check(ctx context.Context, ms []Migration) error {
	p, err := m.Plan(ctx, ms)
	if err != nil {
		return err
	}
	for _, s := range p.Stores {
		if len(s.Steps) == 0 {
			continue
		}
		return SchemaBehind(s.Store, s.Current, s.Head, s.Resume, s.Steps[0].Name)
	}
	return nil
}

// StoreVersion is what a node found for one store: the version the
// database holds and the one this binary needs. Ahead is a database above
// the binary's version that this binary may still run on (its floor, the
// oldest release that works on it, is this binary's or older).
type StoreVersion struct {
	Store  string `json:"store"`
	Found  int    `json:"found"`
	Wanted int    `json:"wanted"`
	Ahead  bool   `json:"ahead,omitempty"`
	// Floor is the highest floor among the rows above the binary's version
	// (Ahead only).
	Floor string `json:"floor,omitempty"`
	// ContractPending is a store whose only missing steps are contract steps:
	// the binary runs on it, and the steps wait for --contract.
	ContractPending bool `json:"contract_pending,omitempty"`
}

// SchemaVersions is what Open found: every store the binary lists.
type SchemaVersions struct {
	Stores []StoreVersion
}

// Open is the node's question (design §5): is this database at my version?
// nil versions and no error when ms is empty (nothing is versioned yet, so
// the shape comparison is the whole check); otherwise the refusal of §5's
// table, from arbor_migration alone: schema_unversioned (no version table:
// the caller has run the stores' create, so the database has tables),
// schema_behind (below the binary's version, or a step unfinished),
// schema_diverged, schema_ahead (above the binary's version past the
// floor). A database above the binary's version whose floor is this binary's
// release or older is accepted, and says so in the result. It writes
// nothing and takes no lock. database names the database for the refusal.
func (m *Migrator) Open(ctx context.Context, ms []Migration, database string) (*SchemaVersions, error) {
	if len(ms) == 0 {
		return &SchemaVersions{}, nil
	}
	if err := ValidateMigrations(ms); err != nil {
		return nil, err
	}
	rows, exists, err := m.backend.Rows(ctx)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, SchemaUnversioned(database)
	}
	p, err := m.plan(ms, rows, true)
	if err != nil {
		return nil, err
	}
	out := &SchemaVersions{}
	for _, s := range p.Stores {
		if len(s.Steps) > 0 {
			return nil, SchemaBehind(s.Store, s.Current, s.Head, s.Resume, s.Steps[0].Name)
		}
		out.Stores = append(out.Stores, StoreVersion{Store: s.Store, Found: s.Current, Wanted: s.Head, Ahead: s.Ahead, Floor: s.Floor, ContractPending: s.ContractPending})
	}
	return out, nil
}

// Apply brings the database to the binary's version of every store. It takes
// the migration lock (conflict.migrate_running when another holds it),
// creates the version table if absent, re-reads the database under the lock
// and applies each store's missing migrations in version order, stopping at
// the first failure; a transactional step that fails records nothing.
func (m *Migrator) Apply(ctx context.Context, ms []Migration) (*MigrationReport, error) {
	if err := ValidateMigrations(ms); err != nil {
		return nil, err
	}
	release, err := m.backend.Lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if m.opts.Bootstrap != nil {
		if err := m.opts.Bootstrap(ctx); err != nil {
			return nil, err
		}
	}
	if err := m.backend.Ensure(ctx); err != nil {
		return nil, err
	}
	rows, _, err := m.backend.Rows(ctx)
	if err != nil {
		return nil, err
	}
	p, err := m.runPlan(ctx, ms, rows)
	if err != nil {
		return nil, err
	}
	svc, err := m.backfillServices(ctx, p)
	if err != nil {
		return nil, err
	}
	report := &MigrationReport{}
	driver := m.backend.Driver()
	for _, s := range p.Stores {
		for _, mig := range s.Steps {
			text, ok := mig.SQL[driver]
			if !ok {
				return report, Internal(fmt.Sprintf("migration %s/%d (%s) has no %s SQL", mig.Store, mig.Version, mig.Name, driver), nil)
			}
			row := MigrationRow{
				Store: mig.Store, Version: mig.Version, Name: mig.Name, Checksum: mig.Checksum(),
				Kind: mig.Kind, Floor: mig.Floor, Release: mig.Release,
				StartedAt: m.clock.Now(), Binary: m.binary,
			}
			// a resumed step keeps the time it first began
			for _, r := range rows {
				if r.Store == mig.Store && r.Version == mig.Version {
					row.StartedAt = r.StartedAt
				}
			}
			if !mig.NonTransactional && mig.Backfill == nil {
				row.AppliedAt = m.clock.Now()
			}
			ms := MigrationStep{
				Migration: mig, SQL: text, Row: row,
				Timeouts: MigrationTimeouts{Lock: m.opts.LockTimeout, Statement: m.opts.StatementTimeout},
				Now:      m.clock.Now,
			}
			if mig.Backfill != nil {
				err = m.applyBackfill(ctx, svc, mig, ms)
			} else {
				err = m.backend.Apply(ctx, ms)
			}
			if err != nil {
				return report, fmt.Errorf("migrate %s %d %s: %w", mig.Store, mig.Version, mig.Name, err)
			}
			if mig.NonTransactional || mig.Backfill != nil {
				row.AppliedAt = m.clock.Now()
			}
			report.Applied = append(report.Applied, row)
			// a table that gained a column or an index has no statistics
			// worth the name until it is analyzed (design §3); the step is
			// applied and recorded either way, so a failure here is said as
			// the analyze's own
			if a, ok := m.backend.(MigrationAnalyzer); ok {
				if tables := TouchedTables(text); len(tables) > 0 {
					if err := a.Analyze(ctx, tables); err != nil {
						return report, fmt.Errorf("migrate %s %d %s: the step is applied; analyzing %s failed: %w", mig.Store, mig.Version, mig.Name, strings.Join(tables, ", "), err)
					}
				}
			}
		}
	}
	for _, s := range p.Stores {
		found := s.Head
		switch {
		case s.Ahead:
			found = s.Current
		case len(s.Deferred) > 0:
			found = s.Deferred[0].Version - 1
		}
		report.Stores = append(report.Stores, StoreVersion{Store: s.Store, Found: found, Wanted: s.Head, Ahead: s.Ahead, Floor: s.Floor, ContractPending: len(s.Deferred) > 0})
		for _, d := range s.Deferred {
			report.Deferred = append(report.Deferred, MigrationRow{Store: d.Store, Version: d.Version, Name: d.Name, Kind: d.Kind, Floor: d.Floor, Release: d.Release})
		}
	}
	if len(report.Applied) > 0 || len(rows) > 0 {
		after, _, err := m.backend.Rows(ctx)
		if err != nil {
			return report, err
		}
		if err := m.syncArchiveWrite(ctx, ms, after); err != nil {
			return report, err
		}
	}
	return report, nil
}

// plan compares the database's rows with the binary's list. The stores are
// taken in the order the list first names them. open is the node's reading
// (Open): a database above the binary's version is accepted when every row
// above it names a floor this binary's schema release meets; the migrator's
// own reading (Plan, Apply) refuses it, since an older migrate never claims
// to have brought a newer database up.
func (m *Migrator) plan(ms []Migration, rows []MigrationRow, open bool) (*MigrationPlan, error) {
	p := &MigrationPlan{Driver: m.backend.Driver()}
	var order []string
	byStore := map[string][]Migration{}
	for _, mig := range ms {
		if _, ok := byStore[mig.Store]; !ok {
			order = append(order, mig.Store)
		}
		byStore[mig.Store] = append(byStore[mig.Store], mig)
	}
	have := map[string]map[int]MigrationRow{}
	for _, r := range rows {
		if have[r.Store] == nil {
			have[r.Store] = map[int]MigrationRow{}
		}
		have[r.Store][r.Version] = r
	}
	// every store is judged before any is planned, so a database that is
	// ahead or diverged in one store is refused whole
	for _, store := range order {
		list := byStore[store]
		head := len(list)
		applied := have[store]
		versions := make([]int, 0, len(applied))
		for v := range applied {
			versions = append(versions, v)
		}
		sort.Ints(versions)
		current := 0
		var unfinished *MigrationRow
		var prev *MigrationRow
		var aheadRows []MigrationRow
		for i, v := range versions {
			r := applied[v]
			if v != i+1 {
				return nil, SchemaDiverged(store, i+1, fmt.Sprintf("version %d is applied but version %d is not: a gap in the history", v, i+1))
			}
			if prev != nil && !prev.Applied() {
				return nil, SchemaDiverged(store, prev.Version, fmt.Sprintf("version %d is applied above the unfinished version %d", v, prev.Version))
			}
			if v > head {
				if !r.Applied() {
					return nil, SchemaAhead(store, v, head)
				}
				aheadRows = append(aheadRows, r)
				current = v
				prev = &r
				continue
			}
			mig := list[v-1]
			if r.Checksum != mig.Checksum() || r.Name != mig.Name {
				return nil, SchemaDiverged(store, v, fmt.Sprintf("the database applied %q with checksum %.12s; this binary has %q with checksum %.12s", r.Name, r.Checksum, mig.Name, mig.Checksum()))
			}
			if prev != nil && prev.Applied() && r.Applied() && r.AppliedAt.Before(prev.AppliedAt) {
				return nil, SchemaDiverged(store, v, fmt.Sprintf("version %d was applied before version %d", v, prev.Version))
			}
			if r.Applied() {
				current = v
			} else {
				cp := r
				unfinished = &cp
			}
			prev = &r
		}
		if current > head {
			if !open {
				return nil, SchemaAhead(store, current, head)
			}
			floor, ok := floorMet(aheadRows, schemaRelease(ms))
			if !ok {
				return nil, SchemaAheadNeeds(store, current, head, releaseNeeded(aheadRows))
			}
			p.Stores = append(p.Stores, StorePlan{Store: store, Current: current, Head: head, Ahead: true, Floor: floor})
			continue
		}
		sp := StorePlan{Store: store, Current: current, Head: head}
		if unfinished != nil {
			sp.Current = unfinished.Version - 1
			sp.Resume = true
			sp.Steps = append(sp.Steps, list[unfinished.Version-1:]...)
		} else if current < head {
			sp.Steps = append(sp.Steps, list[current:]...)
		}
		if open && !sp.Resume && onlyContract(sp.Steps) {
			// the binary does not use what a contract step removes (a
			// release's contract drops what the release before it no longer
			// uses): it runs, and the step waits for a migrate --contract
			sp.Deferred, sp.Steps, sp.ContractPending = sp.Steps, nil, true
		}
		p.Stores = append(p.Stores, sp)
	}
	return p, nil
}

// SchemaBehind is the refusal of a database below the binary's version of a
// store, or with a non-transactional step unfinished (unfinished names it).
func SchemaBehind(store string, found, wanted int, unfinished bool, step string) *Error {
	reason := fmt.Sprintf("the database holds version %d of the %s store and this binary needs %d: run `arbor admin migrate`", found, store, wanted)
	if unfinished {
		reason = fmt.Sprintf("the %s store's migration %q began and did not finish: run `arbor admin migrate` to resume it", store, step)
	}
	return Conflict(CodeSchemaBehind, reason).WithRetryable(false).WithDetails(versionDetails(store, found, wanted)...)
}

// SchemaAhead is the refusal of a database above the binary's version of a
// store: run a newer binary.
func SchemaAhead(store string, found, wanted int) *Error {
	return Conflict(CodeSchemaAhead,
		fmt.Sprintf("the database holds version %d of the %s store and this binary has only %d: run a newer Arbor", found, store, wanted)).
		WithRetryable(false).WithDetails(versionDetails(store, found, wanted)...)
}

// SchemaAheadNeeds is SchemaAhead for a database that records the release it
// needs: the highest floor among the migrations above the binary's version.
func SchemaAheadNeeds(store string, found, wanted int, release string) *Error {
	if release == "" {
		return SchemaAhead(store, found, wanted)
	}
	return Conflict(CodeSchemaAhead,
		fmt.Sprintf("the database holds version %d of the %s store and this binary has only %d: it needs Arbor release %s or newer, run that binary", found, store, wanted, release)).
		WithRetryable(false).WithDetails(append(versionDetails(store, found, wanted),
		Detail{Field: "release", Code: "release", Message: "the oldest release that runs this database", Value: release})...)
}

// SchemaUnversioned is the refusal of a database that has tables and no
// arbor_migration: it predates the migration path.
func SchemaUnversioned(database string) *Error {
	return Conflict(CodeSchemaUnversioned,
		"this database has tables and no migration history: it predates the migration path; restore a backup made by a release that has one, or delete it and run `arbor admin migrate` on an empty database (database: "+database+")").
		WithRetryable(false)
}

// SchemaDiverged is the refusal of a database whose history is not the
// binary's: version names the migration, what says how.
func SchemaDiverged(store string, version int, what string) *Error {
	return Conflict(CodeSchemaDiverged,
		fmt.Sprintf("the %s store's history differs from this binary's at version %d: %s (run `arbor admin migrate --plan` to see it; the database needs the binary that made it)", store, version, what)).
		WithRetryable(false).
		WithDetails(Detail{Field: "store", Code: "store", Message: "the store", Value: store},
			Detail{Field: "version", Code: "version", Message: "the version where the history differs", Value: strconv.Itoa(version)})
}

// MigrateRunning is the refusal of a migration while another holds the lock
// (holder says who, a pid or a lock's name, when known).
func MigrateRunning(holder string) *Error {
	reason := "another migration (or, on SQLite, a node) holds the database's migration lock"
	if holder != "" {
		reason += " (" + holder + ")"
	}
	return Conflict(CodeMigrateRunning, reason).WithRetryable(true)
}

// MigrateNoSpace is the refusal of a SQLite migration whose backup does not
// fit beside the database: need bytes are wanted (the file and its WAL) and
// free are there, in dir.
func MigrateNoSpace(dir string, need, free uint64) *Error {
	return New(CodeMigrateNoSpace,
		fmt.Sprintf("the backup a migration writes first needs %d bytes in %s and %d are free: free the space, or run with --no-backup --yes to migrate without the undo", need, dir, free)).
		WithRetryable(false).
		WithDetails(Detail{Field: "dir", Code: "dir", Message: "where the backup would be written", Value: dir},
			Detail{Field: "need", Code: "bytes", Message: "the room the backup needs", Value: strconv.FormatUint(need, 10)},
			Detail{Field: "free", Code: "bytes", Message: "the room the disk has", Value: strconv.FormatUint(free, 10)})
}

func versionDetails(store string, found, wanted int) []Detail {
	return []Detail{
		{Field: "store", Code: "store", Message: "the store", Value: store},
		{Field: "found", Code: "version", Message: "the version the database holds", Value: strconv.Itoa(found)},
		{Field: "wanted", Code: "version", Message: "the version this binary needs", Value: strconv.Itoa(wanted)},
	}
}

// SplitStatements splits SQL text into its statements at semicolons that are
// not inside a quoted string or identifier, a dollar-quoted body, a line
// comment or a block comment. A non-transactional step runs one statement
// at a time (CREATE INDEX CONCURRENTLY cannot run inside the implicit
// transaction a multi-statement command makes). Empty statements are
// dropped.
func SplitStatements(sql string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" && !commentOnly(s) {
			out = append(out, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == '-' && strings.HasPrefix(sql[i:], "--"):
			j := strings.IndexByte(sql[i:], '\n')
			if j < 0 {
				j = len(sql) - i
			}
			cur.WriteString(sql[i : i+j])
			i += j
		case c == '/' && strings.HasPrefix(sql[i:], "/*"):
			j := strings.Index(sql[i+2:], "*/")
			end := len(sql)
			if j >= 0 {
				end = i + 2 + j + 2
			}
			cur.WriteString(sql[i:end])
			i = end
		case c == '\'' || c == '"':
			j := i + 1
			for j < len(sql) {
				if sql[j] == c {
					if j+1 < len(sql) && sql[j+1] == c { // doubled quote
						j += 2
						continue
					}
					break
				}
				j++
			}
			end := min(j+1, len(sql))
			cur.WriteString(sql[i:end])
			i = end
		case c == '$':
			tag := dollarTag(sql[i:])
			if tag == "" {
				cur.WriteByte(c)
				i++
				break
			}
			j := strings.Index(sql[i+len(tag):], tag)
			end := len(sql)
			if j >= 0 {
				end = i + len(tag) + j + len(tag)
			}
			cur.WriteString(sql[i:end])
			i = end
		case c == ';':
			flush()
			i++
		default:
			cur.WriteByte(c)
			i++
		}
	}
	flush()
	return out
}

// dollarTag is the opening tag ($$ or $name$) at the start of s, or "".
func dollarTag(s string) string {
	for j := 1; j < len(s); j++ {
		switch ch := s[j]; {
		case ch == '$':
			return s[:j+1]
		case ch == '_' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || j > 1 && ch >= '0' && ch <= '9':
		default:
			return ""
		}
	}
	return ""
}

// commentOnly reports whether s is nothing but comments and white space.
func commentOnly(s string) bool {
	for {
		s = strings.TrimSpace(s)
		switch {
		case s == "":
			return true
		case strings.HasPrefix(s, "--"):
			j := strings.IndexByte(s, '\n')
			if j < 0 {
				return true
			}
			s = s[j+1:]
		case strings.HasPrefix(s, "/*"):
			j := strings.Index(s, "*/")
			if j < 0 {
				return true
			}
			s = s[j+2:]
		default:
			return false
		}
	}
}

// schemaRelease is the binary's schema release: the highest Release any of
// its migrations names (design §2; M6 reads it from schema.lock). "" when
// none names one, and a binary with no release meets no floor.
func schemaRelease(ms []Migration) string {
	best := ""
	for _, m := range ms {
		if m.Release != "" && (best == "" || compareRelease(m.Release, best) > 0) {
			best = m.Release
		}
	}
	return best
}

// floorMet reports whether this binary's release meets the floor of every
// row above its version: each row names one, and none is above the binary's
// release. It returns the highest floor.
func floorMet(rows []MigrationRow, release string) (string, bool) {
	top := ""
	for _, r := range rows {
		if r.Floor == "" || release == "" {
			return "", false
		}
		c, ok := tryCompareRelease(r.Floor, release)
		if !ok || c > 0 {
			return "", false
		}
		if top == "" || compareRelease(r.Floor, top) > 0 {
			top = r.Floor
		}
	}
	return top, true
}

// releaseNeeded is the release to name when a database is refused as ahead:
// the highest floor its rows above the binary record, else the highest
// release that introduced one of them.
func releaseNeeded(rows []MigrationRow) string {
	pick := func(get func(MigrationRow) string) string {
		best := ""
		for _, r := range rows {
			if v := get(r); v != "" && (best == "" || compareRelease(v, best) > 0) {
				best = v
			}
		}
		return best
	}
	if f := pick(func(r MigrationRow) string { return r.Floor }); f != "" {
		return f
	}
	return pick(func(r MigrationRow) string { return r.Release })
}

// compareRelease orders two release tags (v1.2.3, v1.2.3-rc1) by semantic
// version, a tag it cannot read after one it can; tryCompareRelease says
// whether both could be read.
func compareRelease(a, b string) int {
	c, _ := tryCompareRelease(a, b)
	return c
}

func tryCompareRelease(a, b string) (int, bool) {
	pa, oka := parseRelease(a)
	pb, okb := parseRelease(b)
	switch {
	case !oka && !okb:
		return strings.Compare(a, b), false
	case !oka:
		return -1, false
	case !okb:
		return 1, false
	}
	for i := 0; i < 3; i++ {
		if pa.num[i] != pb.num[i] {
			if pa.num[i] < pb.num[i] {
				return -1, true
			}
			return 1, true
		}
	}
	switch {
	case pa.pre == pb.pre:
		return 0, true
	case pa.pre == "":
		return 1, true
	case pb.pre == "":
		return -1, true
	}
	return strings.Compare(pa.pre, pb.pre), true
}

type releaseTag struct {
	num [3]int
	pre string
}

func parseRelease(s string) (releaseTag, bool) {
	var t releaseTag
	s = strings.TrimPrefix(s, "v")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	if i := strings.IndexByte(s, '-'); i >= 0 {
		t.pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return t, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return t, false
		}
		t.num[i] = n
	}
	return t, true
}
