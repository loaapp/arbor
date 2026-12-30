//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// pgDatabase is a Postgres database as the contract suite reaches it: each
// Backend is a pool of its own, as a second migrator's would be.
type pgDatabase struct {
	pool *pgxpool.Pool
}

func newPGDatabase(t *testing.T) *pgDatabase {
	return &pgDatabase{pool: integtest.NewPool(t, adminURL)}
}

func (d *pgDatabase) Backend(t *testing.T) domain.MigrationBackend {
	return postgres.NewMigrationBackend(integtest.NewSiblingPool(t, d.pool))
}

func (d *pgDatabase) exists(t *testing.T, q string, args ...any) bool {
	t.Helper()
	var n int
	require.NoError(t, d.pool.QueryRow(context.Background(), q, args...).Scan(&n))
	return n > 0
}

func (d *pgDatabase) HasTable(t *testing.T, name string) bool {
	return d.exists(t, `SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = $1`, name)
}
func (d *pgDatabase) HasColumn(t *testing.T, table, column string) bool {
	return d.exists(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2`, table, column)
}
func (d *pgDatabase) HasIndex(t *testing.T, name string) bool {
	return d.exists(t, `SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND indexname = $1`, name)
}
func (d *pgDatabase) Fix(t *testing.T) {
	_, err := d.pool.Exec(context.Background(), `CREATE TABLE synth_blocker (id integer)`)
	require.NoError(t, err)
}
func (d *pgDatabase) DeleteRow(t *testing.T, store string, version int) {
	_, err := d.pool.Exec(context.Background(), `DELETE FROM arbor_migration WHERE store = $1 AND version = $2`, store, version)
	require.NoError(t, err)
}
func (d *pgDatabase) SetAppliedAt(t *testing.T, store string, version int, at time.Time) {
	_, err := d.pool.Exec(context.Background(), `UPDATE arbor_migration SET applied_at = $1 WHERE store = $2 AND version = $3`, at, store, version)
	require.NoError(t, err)
}

func TestMigrationBackendContract(t *testing.T) {
	migratetest.Run(t, migratetest.Harness{New: func(t *testing.T) migratetest.Database { return newPGDatabase(t) }})
}

type tickClock struct{ t time.Time }

func (c *tickClock) Now() time.Time { c.t = c.t.Add(time.Second); return c.t }

func pgRunner(b domain.MigrationBackend, opts domain.MigrateOptions) *domain.Migrator {
	return domain.NewMigrator(b, &tickClock{t: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)}, "test", opts)
}

// The lock is a session advisory lock: one held by any other session on the
// database refuses a migration, and one on another database does not.
func TestMigrationLockIsTheDatabasesAdvisoryLock(t *testing.T) {
	ctx := context.Background()
	d := newPGDatabase(t)
	other := newPGDatabase(t)

	first := d.Backend(t)
	release, err := first.Lock(ctx)
	require.NoError(t, err)

	_, err = pgRunner(d.Backend(t), domain.MigrateOptions{}).Apply(ctx, migratetest.Synth())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateRunning), "%v", err)

	// the same handle twice, and a third on the same database
	_, err = first.Lock(ctx)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateRunning))

	// another database has its own lock
	_, err = pgRunner(other.Backend(t), domain.MigrateOptions{}).Apply(ctx, migratetest.Synth())
	require.NoError(t, err)

	release()
	var held int
	require.NoError(t, d.pool.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND granted`).Scan(&held))
	assert.Zero(t, held, "released: no advisory lock is left on the server's session")
	_, err = pgRunner(d.Backend(t), domain.MigrateOptions{}).Apply(ctx, migratetest.Synth())
	require.NoError(t, err)
}

// A migrator that dies drops its lock with its connection: the server
// ends the session that holds it.
func TestMigrationLockGoesWithItsConnection(t *testing.T) {
	ctx := context.Background()
	d := newPGDatabase(t)
	b := d.Backend(t)
	release, err := b.Lock(ctx)
	require.NoError(t, err)
	defer release() // the dead connection goes back to its pool, which the test's cleanup closes

	var terminated int
	require.NoError(t, d.pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT pg_terminate_backend(pid) FROM pg_locks WHERE locktype = 'advisory' AND granted AND pid <> pg_backend_pid()) t`).Scan(&terminated))
	require.Equal(t, 1, terminated, "one session held the lock")

	// the lock is free for the next migrator, with no cleanup
	_, err = pgRunner(d.Backend(t), domain.MigrateOptions{}).Apply(ctx, migratetest.Synth())
	require.NoError(t, err, "no lock is left behind")
}

// The step runs under the limits the runner was given, transactional or not.
func TestMigrationStepsRunUnderTheirLimits(t *testing.T) {
	ctx := context.Background()
	d := newPGDatabase(t)
	probe := func(table string, nonTx bool) domain.Migration {
		sql := `CREATE TABLE ` + table + ` AS SELECT current_setting('lock_timeout') AS lock_timeout, current_setting('statement_timeout') AS statement_timeout`
		return domain.Migration{Store: "probe", Version: 1, Name: "probe", Kind: domain.MigrationExpand, NonTransactional: nonTx,
			SQL: map[string]string{domain.DriverSQLite: sql, domain.DriverPostgres: sql}}
	}
	for table, nonTx := range map[string]bool{"probe_tx": false, "probe_nontx": true} {
		m := probe(table, nonTx)
		m.Store = table
		_, err := pgRunner(d.Backend(t), domain.MigrateOptions{LockTimeout: 1500 * time.Millisecond, StatementTimeout: 90 * time.Second}).Apply(ctx, []domain.Migration{m})
		require.NoError(t, err, table)
		var lock, stmt string
		require.NoError(t, d.pool.QueryRow(ctx, `SELECT lock_timeout, statement_timeout FROM `+table).Scan(&lock, &stmt))
		assert.Equal(t, "1500ms", lock, table)
		assert.Equal(t, "90s", stmt, table)
	}

	// the defaults: 5 s and 30 min
	m := probe("probe_default", false)
	m.Store = "probe_default"
	_, err := pgRunner(d.Backend(t), domain.MigrateOptions{}).Apply(ctx, []domain.Migration{m})
	require.NoError(t, err)
	var lock, stmt string
	require.NoError(t, d.pool.QueryRow(ctx, `SELECT lock_timeout, statement_timeout FROM probe_default`).Scan(&lock, &stmt))
	assert.Equal(t, "5s", lock)
	assert.Equal(t, "30min", stmt)
}

// A step that waits behind a long transaction fails at its lock_timeout,
// undone and unrecorded, instead of queueing writers behind its request.
func TestMigrationStepWaitingForALockFailsAtItsTimeout(t *testing.T) {
	ctx := context.Background()
	d := newPGDatabase(t)
	history := migratetest.Synth()
	_, err := pgRunner(d.Backend(t), domain.MigrateOptions{}).Apply(ctx, history[:1])
	require.NoError(t, err)

	holder, err := d.pool.Begin(ctx)
	require.NoError(t, err)
	_, err = holder.Exec(ctx, `LOCK TABLE synth_item IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	b := d.Backend(t)
	_, err = pgRunner(b, domain.MigrateOptions{LockTimeout: 50 * time.Millisecond}).Apply(ctx, history)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	assert.Contains(t, err.Error(), "lock_timeout")
	rows, _, err := b.Rows(ctx)
	require.NoError(t, err)
	assert.Len(t, rows, 1, "nothing was recorded for the step that timed out")
	assert.False(t, d.HasColumn(t, "synth_item", "note"))

	require.NoError(t, holder.Rollback(ctx))
	_, err = pgRunner(b, domain.MigrateOptions{LockTimeout: 5 * time.Second}).Apply(ctx, history)
	require.NoError(t, err, "the long transaction is over")
}

// DDL is transactional on Postgres: a step's statements before the failing
// one leave nothing, and a non-transactional step outside a held lock gives
// the pooled connection back with no limits of its own.
func TestMigrationNonTransactionalStepLeavesNoLimitsOnTheConnection(t *testing.T) {
	ctx := context.Background()
	d := newPGDatabase(t)
	pool := integtest.NewSiblingPool(t, d.pool, integtest.WithMaxConns(1))
	b := postgres.NewMigrationBackend(pool)
	require.NoError(t, b.Ensure(ctx))
	ms := migratetest.SynthBlockedNonTx()
	_, err := pgRunner(postgres.NewMigrationBackend(d.pool), domain.MigrateOptions{}).Apply(ctx, ms[:2])
	require.NoError(t, err)
	d.Fix(t)

	m := ms[2]
	text := m.SQL[domain.DriverPostgres]
	row := domain.MigrationRow{Store: m.Store, Version: m.Version, Name: m.Name, Checksum: m.Checksum(), Kind: m.Kind, StartedAt: time.Now(), Binary: "t"}
	require.NoError(t, b.Apply(ctx, domain.MigrationStep{Migration: m, SQL: text, Row: row,
		Timeouts: domain.MigrationTimeouts{Lock: 3 * time.Second, Statement: time.Minute}, Now: time.Now}))
	var lock string
	require.NoError(t, pool.QueryRow(ctx, `SHOW lock_timeout`).Scan(&lock))
	assert.Equal(t, "0", lock, "the one pooled connection was reset")
}
