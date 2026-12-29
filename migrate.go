package arbor

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/loaapp/arbor/domain"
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

// schemaMigrations is every store's migrations, in the order they are
// applied. Wave M3 makes each store export its own; until then none does.
func schemaMigrations() []domain.Migration { return nil }

type migrateOptions struct {
	migrations []domain.Migration
	clock      domain.Clock
	binary     string
	limits     domain.MigrateOptions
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
	o := newMigrateOptions(opts)
	pgURL, path, err := migrateTarget(cfg)
	if err != nil {
		return err
	}
	if path != "" {
		return migrateSQLite(ctx, path, o)
	}
	pool, err := postgres.NewPool(ctx, pgURL)
	if err != nil {
		return domain.Unavailable("postgres connect", err)
	}
	defer pool.Close()
	o.limits.Bootstrap = func(ctx context.Context) error {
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
	_, err = domain.NewMigrator(postgres.NewMigrationBackend(pool), o.clock, o.binary, o.limits).Apply(ctx, o.migrations)
	return err
}

func migrateSQLite(ctx context.Context, path string, o migrateOptions) error {
	if pid, running := sqlite.Running(path); running {
		return domain.MigrateRunning("a node holds " + path + ", pid " + itoa(pid))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return domain.Unavailable("create data dir", err)
	}
	// beside, not as a node: no lease is touched and no lock is taken by the
	// open; the runner takes the lock itself, for its run
	s, err := sqlite.OpenBeside(path)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()
	_, err = domain.NewMigrator(sqlite.NewMigrationBackend(s.DB(), path), o.clock, o.binary, o.limits).Apply(ctx, o.migrations)
	return err
}

// MigratePlan is what Migrate would apply to the configured database, and it
// writes nothing: no table is made, no lock taken, no file created. A
// Postgres database that has none of the kernel's schema yet (or a SQLite
// file that does not exist) plans every migration of every store.
func MigratePlan(ctx context.Context, cfg Config, opts ...MigrateOption) (*domain.MigrationPlan, error) {
	o := newMigrateOptions(opts)
	pgURL, path, err := migrateTarget(cfg)
	if err != nil {
		return nil, err
	}
	if path != "" {
		if _, err := os.Stat(path); err != nil {
			return domain.NewMigrator(absentBackend{domain.DriverSQLite}, o.clock, o.binary, o.limits).Plan(ctx, o.migrations)
		}
		s, err := sqlite.OpenBeside(path) // applies the kernel schema if absent, as every admin open does
		if err != nil {
			return nil, err
		}
		defer func() { _ = s.Close() }()
		return domain.NewMigrator(sqlite.NewMigrationBackend(s.DB(), path), o.clock, o.binary, o.limits).Plan(ctx, o.migrations)
	}
	pool, err := postgres.NewPool(ctx, pgURL)
	if err != nil {
		return nil, domain.Unavailable("postgres connect", err)
	}
	defer pool.Close()
	return domain.NewMigrator(postgres.NewMigrationBackend(pool), o.clock, o.binary, o.limits).Plan(ctx, o.migrations)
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
