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
	// NonTransactional is a step that cannot run in a transaction (CREATE
	// INDEX CONCURRENTLY). It must be idempotent: it is recorded unfinished
	// before it runs, and the next migrate runs it again.
	NonTransactional bool
}

// MigrationTx is what a Data step may do to the database it runs in.
type MigrationTx interface {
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
		empty := true
		for _, s := range m.SQL {
			if strings.TrimSpace(s) != "" {
				empty = false
			}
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
}

// MigrationPlan is what Apply would do.
type MigrationPlan struct {
	Driver string
	Stores []StorePlan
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
	}
	return b.String()
}

// MigrationReport is what Apply did: the steps it finished, in order, and
// the plan it ended with.
type MigrationReport struct {
	Applied []MigrationRow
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
}

func (o MigrateOptions) withDefaults() MigrateOptions {
	if o.LockTimeout <= 0 {
		o.LockTimeout = 5 * time.Second
	}
	if o.StatementTimeout <= 0 {
		o.StatementTimeout = 30 * time.Minute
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
	return m.plan(ms, rows)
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
	p, err := m.plan(ms, rows)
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
			if !mig.NonTransactional {
				row.AppliedAt = m.clock.Now()
			}
			err := m.backend.Apply(ctx, MigrationStep{
				Migration: mig, SQL: text, Row: row,
				Timeouts: MigrationTimeouts{Lock: m.opts.LockTimeout, Statement: m.opts.StatementTimeout},
				Now:      m.clock.Now,
			})
			if err != nil {
				return report, fmt.Errorf("migrate %s %d %s: %w", mig.Store, mig.Version, mig.Name, err)
			}
			if mig.NonTransactional {
				row.AppliedAt = m.clock.Now()
			}
			report.Applied = append(report.Applied, row)
		}
	}
	return report, nil
}

// plan compares the database's rows with the binary's list. The stores are
// taken in the order the list first names them.
func (m *Migrator) plan(ms []Migration, rows []MigrationRow) (*MigrationPlan, error) {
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
			return nil, SchemaAhead(store, current, head)
		}
		sp := StorePlan{Store: store, Current: current, Head: head}
		if unfinished != nil {
			sp.Current = unfinished.Version - 1
			sp.Resume = true
			sp.Steps = append(sp.Steps, list[unfinished.Version-1:]...)
		} else if current < head {
			sp.Steps = append(sp.Steps, list[current:]...)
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

// SchemaUnversioned is the refusal of a database that has tables and no
// arbor_migration: it predates the migration path.
func SchemaUnversioned(database string) *Error {
	return Conflict(CodeSchemaUnversioned,
		"this database has tables and no migration history: it predates the migration path; restore from a backup or start fresh (database: "+database+")").
		WithRetryable(false)
}

// SchemaDiverged is the refusal of a database whose history is not the
// binary's: version names the migration, what says how.
func SchemaDiverged(store string, version int, what string) *Error {
	return Conflict(CodeSchemaDiverged,
		fmt.Sprintf("the %s store's history differs from this binary's at version %d: %s", store, version, what)).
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
