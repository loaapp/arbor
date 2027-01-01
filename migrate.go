package arbor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
	secpg "github.com/loaapp/arbor/secrets/store/postgres"
	secsqlite "github.com/loaapp/arbor/secrets/store/sqlite"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// `arbor admin migrate` over the migration runner
// (docs/2026-12-29-design-migrations.md §3, §5): the database's version table
// (arbor_migration), the lock that keeps two migrators apart, and each
// store's migrations applied in order. The kernel's 001/002 SQL is still the
// bootstrap, applied as before and before the runner; until the baseline
// (wave M8) no store lists a migration, so the runner has nothing to apply
// and only makes the table. A node never migrates: only this command does.

type migrateOptions struct {
	migrations []domain.Migration
	clock      domain.Clock
	binary     string
	limits     domain.MigrateOptions
	// store limits the run to one store's migrations ("" all).
	store string
	// noBackup waives the SQLite backup (--no-backup --yes); freeSpace is
	// how the room for it is asked (nil: the filesystem's).
	noBackup  bool
	freeSpace sqlite.FreeSpace
	// contract is --contract: a contract step is applied (after the nodes'
	// check on Postgres); offline is --offline: the chain across releases,
	// on a database no node is attached to.
	contract, offline bool
	// nodes replaces the nodes' sources on Postgres: the tests' seam.
	nodes domain.NodeSource
	// env reads the Redis password's reference for the fleet's source.
	env func(string) (string, bool)
}

// MigrateOption changes what Migrate and MigratePlan run: the tests' seam
// (a synthetic history stands in for the real migrations until the baseline).
type MigrateOption func(*migrateOptions)

// WithMigrations is the list the runner applies in place of the stores'.
func WithMigrations(ms []domain.Migration) MigrateOption {
	return func(o *migrateOptions) { o.migrations = ms }
}

// WithMigrateClock is the clock the runner stamps its rows with.
func WithMigrateClock(c domain.Clock) MigrateOption { return func(o *migrateOptions) { o.clock = c } }

// WithMigrateBinary is the version string recorded on each row.
func WithMigrateBinary(v string) MigrateOption { return func(o *migrateOptions) { o.binary = v } }

// WithMigrateLimits sets the Postgres lock_timeout and statement_timeout of
// a step (5 s and 30 min by default).
func WithMigrateLimits(l domain.MigrateOptions) MigrateOption {
	return func(o *migrateOptions) { o.limits = l }
}

// WithMigrateStore limits a migrate, a plan or a check to one store's
// migrations (`arbor admin migrate --store`): the name of a store the node
// has, or of one in the history the run was given. An unknown name is
// req.invalid.params, field store. The kernel's bootstrap SQL runs only
// when the store is the kernel or none is named.
func WithMigrateStore(name string) MigrateOption { return func(o *migrateOptions) { o.store = name } }

// WithMigrateNoBackup waives the copy a SQLite migration writes before its
// first step (`arbor admin migrate --no-backup --yes`): the undo of a
// migration is that copy, so the command asks for --yes with it.
func WithMigrateNoBackup() MigrateOption { return func(o *migrateOptions) { o.noBackup = true } }

// WithMigrateFreeSpace is how the SQLite backup's room is asked: the free
// bytes in a directory. The tests' seam (a full disk).
func WithMigrateFreeSpace(f func(dir string) (uint64, error)) MigrateOption {
	return func(o *migrateOptions) { o.freeSpace = f }
}

// WithMigrateContract lets a run apply the contract steps of the history
// (`arbor admin migrate --contract`): without it a store's steps stop before
// its first contract step and the rest are left, reported as deferred. On
// Postgres a contract step is applied only when no node registered on the
// database is older than its floor (conflict.migrate_nodes_behind).
func WithMigrateContract() MigrateOption { return func(o *migrateOptions) { o.contract = true } }

// WithMigrateOffline is `arbor admin migrate --offline`: the run may apply
// the migrations of several releases in one go, as SQLite's always may, on a
// Postgres database no node is attached to (conflict.migrate_nodes_running
// otherwise). It implies nothing about contract steps: --contract asks them.
func WithMigrateOffline() MigrateOption { return func(o *migrateOptions) { o.offline = true } }

// WithMigrateBatch is the most rows a data step reads in a batch (500 by
// default) and how long a batch holds its job (two minutes by default, renewed
// at each batch); zero keeps a default. The tests' seam: a small batch makes a
// step that is killed in the middle of its table.
func WithMigrateBatch(rows int, lease time.Duration) MigrateOption {
	return func(o *migrateOptions) { o.limits.BackfillBudget, o.limits.BackfillLease = rows, lease }
}

// WithMigrateNodes is the nodes' source of a Postgres run in place of the
// fleet's reflection and the database's connections: the tests' seam.
func WithMigrateNodes(n domain.NodeSource) MigrateOption {
	return func(o *migrateOptions) { o.nodes = n }
}

// WithMigrateEnv is how the run reads the environment (the Redis password's
// reference); the tests' seam.
func WithMigrateEnv(f func(string) (string, bool)) MigrateOption {
	return func(o *migrateOptions) { o.env = f }
}

// history is the list the run applies: the options' or the stores', limited
// to the store named.
func (o migrateOptions) history() ([]domain.Migration, error) {
	if o.store == "" {
		return o.migrations, nil
	}
	known := map[string]bool{}
	var names []string
	for _, s := range schemaStores() {
		known[s.name] = true
		names = append(names, s.name)
	}
	for _, m := range o.migrations {
		if !known[m.Store] {
			known[m.Store] = true
			names = append(names, m.Store)
		}
	}
	if !known[o.store] {
		sort.Strings(names)
		return nil, domain.Invalid("no such store: "+o.store, domain.FieldDetail("store", "enum", strings.Join(names, " | ")))
	}
	var out []domain.Migration
	for _, m := range o.migrations {
		if m.Store == o.store {
			out = append(out, m)
		}
	}
	return out, nil
}

func newMigrateOptions(opts []MigrateOption) migrateOptions {
	o := migrateOptions{migrations: schemaMigrations(), clock: SystemClock{}}
	for _, f := range opts {
		f(&o)
	}
	if o.binary == "" {
		o.binary = buildVersion(func(string) string { return "" }).Version
	}
	return o
}

// migrateTarget is the database cfg names: a Postgres URL, or a SQLite file.
func migrateTarget(cfg Config) (postgresURL, sqlitePath string, err error) {
	store := cfg.Store
	if cfg.InMemory || store == "memory" {
		return "", "", domain.Invalid("an in-memory store has nothing to migrate", domain.FieldDetail("store", "enum", "sqlite[:path] | postgres://..."))
	}
	if isPostgres(store) {
		return store, "", nil
	}
	if cfg.PostgresURL == "" && (store == "sqlite" || strings.HasPrefix(store, "sqlite:")) {
		path := strings.TrimPrefix(store, "sqlite:")
		if path == "" || path == "sqlite" {
			path = filepath.Join(cfg.dataDir(), "arbor.db")
		}
		return "", path, nil
	}
	return cfg.PostgresURL, "", nil
}

// Migrate brings the configured database to this binary's version: on
// Postgres the kernel's embedded SQL (the bootstrap, under the lock) and then
// every store's missing migrations; on SQLite the same, on the file, offline. It takes the
// migration lock and is refused with conflict.migrate_running while another
// migrator, or on SQLite a node, holds it.
func Migrate(ctx context.Context, cfg Config, opts ...MigrateOption) error {
	_, err := MigrateReport(ctx, cfg, opts...)
	return err
}

// MigrateReport is Migrate that says what it did: the migrations it applied
// and the versions the database holds after.
func MigrateReport(ctx context.Context, cfg Config, opts ...MigrateOption) (*domain.MigrationReport, error) {
	o := newMigrateOptions(opts)
	ms, err := o.history()
	if err != nil {
		return nil, err
	}
	pgURL, path, err := migrateTarget(cfg)
	if err != nil {
		return nil, err
	}
	if path != "" {
		return migrateSQLite(ctx, cfg, path, ms, o)
	}
	pool, err := migratePool(ctx, pgURL)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	if o.store != "" && o.store != "kernel" {
		o.limits.Bootstrap = nil // another store's run does not touch the kernel's SQL
	} else {
		o.limits.Bootstrap = kernelBootstrap(pool)
	}
	o.limits.AllowContract = o.contract
	o.limits.Offline = o.offline
	o.limits.Nodes = o.nodes
	if o.limits.Nodes == nil {
		var closeEph func() error
		eph, closeEph, err := migrateEphemeral(ctx, cfg, o.env)
		if err != nil {
			return nil, err
		}
		defer func() { _ = closeEph() }()
		o.limits.Nodes = migrateNodeSource(pool, eph, o.clock)
	}
	o.limits.Backfill = func(ctx context.Context) (domain.BackfillServices, error) {
		ss, err := secpg.New(ctx, pool)
		if err != nil {
			return domain.BackfillServices{}, err
		}
		return o.backfillServices(cfg, postgres.Conn(pool), ss)(ctx)
	}
	return domain.NewMigrator(postgres.NewMigrationBackend(pool), o.clock, o.binary, o.limits).Apply(ctx, ms)
}

func kernelBootstrap(pool *pgxpool.Pool) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		// before anything is applied: a routine or a view an older Arbor made
		// that CREATE OR REPLACE cannot change (its return type, kind, input
		// parameter names, defaults it would remove, a view's columns) is
		// refused by name, with the database to delete, instead of the server's
		// bare error. A file is one Exec, one implicit transaction: a migrate
		// that fails in the middle of it leaves nothing of it applied
		// (TestSchemaRoutine_AMigrateThatFailsMidFileAppliesNothing).
		if err := checkRoutinesBeforeMigrate(ctx, pool); err != nil {
			return err
		}
		return postgres.Migrate(ctx, pool, "")
	}
}

// migrateSQLite is the offline migration of a SQLite file. Under the
// migration lock, and before anything writes to the file (no open applies the
// kernel's schema yet, no version table is made), it reads the file through a
// read-only handle, and when there is anything to apply to a database that
// held tables it writes the backup (sqlite.PreMigrateBackup, design §8) from
// that handle: the file exactly as the operator had it. The room is checked
// first and a disk without it refuses the run before a step. Only then is the
// file opened for writing and the runner goes on. A run that fails after the
// backup names it in its error. o.noBackup waives the copy.
func migrateSQLite(ctx context.Context, cfg Config, path string, ms []domain.Migration, o migrateOptions) (*domain.MigrationReport, error) {
	if pid, running := sqlite.Running(path); running {
		return nil, domain.MigrateRunning("a node holds " + path + ", pid " + itoa(pid))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, domain.Unavailable("create data dir", err)
	}
	// no fleet can share the file (the node's lock), so nothing skews: the
	// chain through every release between is allowed (design §8)
	o.limits.Chain = true
	o.limits.AllowContract = o.contract
	late := &lateSQLite{lock: sqlite.NewMigrationBackend(nil, path)}
	// the data steps' services are made once the file is open, which the
	// runner's bootstrap hook does after the backup
	var services func(context.Context) (domain.BackfillServices, error)
	o.limits.Backfill = func(ctx context.Context) (domain.BackfillServices, error) {
		if services == nil {
			return domain.BackfillServices{}, domain.Internal("migration: the database is not open yet", nil)
		}
		return services(ctx)
	}
	defer late.close()
	var backup string
	o.limits.Bootstrap = func(ctx context.Context) error {
		// under the lock, before the version table or a step is written
		if !o.noBackup {
			var err error
			if backup, err = backupBeforeWriting(ctx, path, ms, o); err != nil {
				return err
			}
		}
		// beside, not as a node: no lease is touched and no lock is taken by the
		// open; the runner holds the lock itself, for its run
		s, err := sqlite.OpenBeside(path)
		if err != nil {
			return err
		}
		late.store, late.in = s, sqlite.NewMigrationBackend(s.DB(), path)
		ss, err := secsqlite.New(s.DB())
		if err != nil {
			return err
		}
		services = o.backfillServices(cfg, sqlite.Conn(s.DB()), ss)
		return nil
	}
	m := domain.NewMigrator(late, o.clock, o.binary, o.limits)
	rep, err := m.Apply(ctx, ms)
	if err != nil {
		return rep, namingTheBackup(err, backup)
	}
	rep.Backup = backup
	return rep, nil
}

// backupBeforeWriting is the copy a SQLite run writes first: "" when the file
// does not exist or holds no table, or nothing is to apply. It reads through
// a read-only handle, so what it copies is what the operator had.
func backupBeforeWriting(ctx context.Context, path string, ms []domain.Migration, o migrateOptions) (string, error) {
	if _, err := os.Stat(path); err != nil {
		return "", nil
	}
	ro, err := sqlite.OpenReadOnly(path)
	if err != nil {
		return "", err
	}
	var tables int
	if err := ro.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table'`).Scan(&tables); err != nil {
		_ = ro.Close()
		return "", domain.Unavailable("read the database to back it up", err)
	}
	var plan *domain.MigrationPlan
	if tables > 0 {
		plan, err = domain.NewMigrator(sqlite.NewMigrationBackend(ro, path), o.clock, o.binary, o.limits).Plan(ctx, ms)
	}
	_ = ro.Close()
	if err != nil {
		return "", err
	}
	if plan == nil || plan.Empty() {
		return "", nil
	}
	var from, to int
	for _, sp := range plan.Stores {
		from, to = from+sp.Current, to+sp.Head
	}
	return sqlite.PreMigrateBackup(ctx, path, itoa(from)+"-"+itoa(to), o.freeSpace)
}

// lateSQLite is the SQLite backend of a run whose file is opened for writing
// only after the backup: the lock is the file's own and needs no handle, and
// the rest is the backend over the writable store the runner's bootstrap hook
// opens, which Apply calls before the first of them.
type lateSQLite struct {
	lock  *sqlite.MigrationBackend
	in    *sqlite.MigrationBackend
	store *sqlite.Store
}

var (
	_ domain.MigrationBackend         = (*lateSQLite)(nil)
	_ domain.MigrationBackfillBackend = (*lateSQLite)(nil)
)

func (l *lateSQLite) close() {
	if l.store != nil {
		_ = l.store.Close()
	}
}

func (l *lateSQLite) open() (*sqlite.MigrationBackend, error) {
	if l.in == nil {
		return nil, domain.Internal("migration: the database is not open yet", nil)
	}
	return l.in, nil
}

func (l *lateSQLite) Driver() string                           { return domain.DriverSQLite }
func (l *lateSQLite) Lock(ctx context.Context) (func(), error) { return l.lock.Lock(ctx) }
func (l *lateSQLite) Rows(ctx context.Context) ([]domain.MigrationRow, bool, error) {
	in, err := l.open()
	if err != nil {
		return nil, false, err
	}
	return in.Rows(ctx)
}
func (l *lateSQLite) State(ctx context.Context) (map[string]string, error) {
	in, err := l.open()
	if err != nil {
		return nil, err
	}
	return in.State(ctx)
}
func (l *lateSQLite) Ensure(ctx context.Context) error {
	in, err := l.open()
	if err != nil {
		return err
	}
	return in.Ensure(ctx)
}
func (l *lateSQLite) BeginBackfill(ctx context.Context, step domain.MigrationStep) error {
	in, err := l.open()
	if err != nil {
		return err
	}
	return in.BeginBackfill(ctx, step)
}

func (l *lateSQLite) FinishBackfill(ctx context.Context, step domain.MigrationStep) error {
	in, err := l.open()
	if err != nil {
		return err
	}
	return in.FinishBackfill(ctx, step)
}

func (l *lateSQLite) Apply(ctx context.Context, step domain.MigrationStep) error {
	in, err := l.open()
	if err != nil {
		return err
	}
	return in.Apply(ctx, step)
}

// namingTheBackup says where the copy taken before a failed run is, in the
// error's text and, for a domain error, in its details (the --json envelope).
func namingTheBackup(err error, backup string) error {
	if backup == "" {
		return err
	}
	msg := "; the database was copied to " + backup + " before the run (docs/upgrading.md: restoring it)"
	if de := domain.As(err); de != nil {
		c := *de
		c.Details = append(slices.Clone(de.Details), domain.Detail{Field: "backup", Code: "path", Message: "the copy taken before the run", Value: backup})
		return fmt.Errorf("%w%s", &c, msg)
	}
	return fmt.Errorf("%w%s", err, msg)
}

// MigratePlan is what Migrate would apply to the configured database, and it
// writes nothing: no table is made, no lock taken, no file created. A
// Postgres database that has none of the kernel's schema yet (or a SQLite
// file that does not exist) plans every migration of every store.
func MigratePlan(ctx context.Context, cfg Config, opts ...MigrateOption) (*domain.MigrationPlan, error) {
	o := newMigrateOptions(opts)
	ms, err := o.history()
	if err != nil {
		return nil, err
	}
	pgURL, path, err := migrateTarget(cfg)
	if err != nil {
		return nil, err
	}
	if path != "" {
		o.limits.Chain = true // as the run: a file has no fleet
		o.limits.AllowContract = o.contract
		if _, err := os.Stat(path); err != nil {
			return domain.NewMigrator(absentBackend{domain.DriverSQLite}, o.clock, o.binary, o.limits).Plan(ctx, ms)
		}
		s, err := sqlite.OpenBeside(path) // applies the kernel schema if absent, as every admin open does
		if err != nil {
			return nil, err
		}
		defer func() { _ = s.Close() }()
		return domain.NewMigrator(sqlite.NewMigrationBackend(s.DB(), path), o.clock, o.binary, o.limits).Plan(ctx, ms)
	}
	pool, err := migratePool(ctx, pgURL)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	o.limits.AllowContract = o.contract
	o.limits.Offline = o.offline
	o.limits.Nodes = o.nodes
	if o.limits.Nodes == nil && (o.contract || o.offline) {
		eph, closeEph, err := migrateEphemeral(ctx, cfg, o.env)
		if err != nil {
			return nil, err
		}
		defer func() { _ = closeEph() }()
		o.limits.Nodes = migrateNodeSource(pool, eph, o.clock)
	}
	return domain.NewMigrator(postgres.NewMigrationBackend(pool), o.clock, o.binary, o.limits).Plan(ctx, ms)
}

// MigrateCheck is nil, with the plan it read (nothing to apply), when the
// configured database is at this binary's version of every store (or of the
// one WithMigrateStore names); conflict.schema_behind otherwise, and
// schema_ahead or schema_diverged as MigratePlan. It writes nothing.
func MigrateCheck(ctx context.Context, cfg Config, opts ...MigrateOption) (*domain.MigrationPlan, error) {
	p, err := MigratePlan(ctx, cfg, opts...)
	if err != nil {
		return nil, err
	}
	for _, s := range p.Stores {
		if len(s.Steps) > 0 {
			return nil, domain.SchemaBehind(s.Store, s.Current, s.Head, s.Resume, s.Steps[0].Name)
		}
	}
	return p, nil
}

// absentBackend is a database that does not exist yet: nothing in it, and
// nothing it can apply.
type absentBackend struct{ driver string }

func (a absentBackend) Driver() string { return a.driver }
func (absentBackend) Lock(context.Context) (func(), error) {
	return nil, domain.Internal("migration: there is no database to lock", nil)
}
func (absentBackend) Rows(context.Context) ([]domain.MigrationRow, bool, error) {
	return nil, false, nil
}
func (absentBackend) State(context.Context) (map[string]string, error) {
	return map[string]string{}, nil
}
func (absentBackend) Ensure(context.Context) error {
	return domain.Internal("migration: there is no database to write", nil)
}
func (absentBackend) Apply(context.Context, domain.MigrationStep) error {
	return domain.Internal("migration: there is no database to write", nil)
}

// migratePool is the Postgres pool of a migrate, named so the node check
// never counts it as a node.
func migratePool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := postgres.ParsePoolConfig(url)
	if err != nil {
		return nil, domain.Unavailable("postgres connect", err)
	}
	cfg.ConnConfig.RuntimeParams["application_name"] = migrateAppName
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, domain.Unavailable("postgres connect", err)
	}
	return pool, nil
}

// migrateEphemeral opens the ephemeral store the fleet's reflection is in,
// when the configuration has a Redis one; nil (and a no-op closer) when not:
// the database's own connections are then the only source.
func migrateEphemeral(ctx context.Context, cfg Config, lookup func(string) (string, bool)) (domain.EphemeralStore, func() error, error) {
	_, eph := cfg.storeSpecs()
	if !(strings.HasPrefix(eph, "redis:") || strings.HasPrefix(eph, "rediss://")) || eph == "redis:" {
		return nil, func() error { return nil }, nil
	}
	if lookup == nil {
		lookup = processEnv
	}
	s, closer, err := openRedisSpec(ctx, "ephemeral", eph, lookup, redisPools{Readers: 1}, nil)
	if err != nil {
		return nil, nil, err
	}
	return s, closer, nil
}
