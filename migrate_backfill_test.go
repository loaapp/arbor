package arbor

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
	"github.com/loaapp/arbor/secrets"
	secsqlite "github.com/loaapp/arbor/secrets/store/sqlite"
	"github.com/loaapp/arbor/store/sqlite"
)

// Data steps in batches (docs/2026-12-29-design-migrations.md §7, wave M7) on a
// real SQLite file: the refusal of a sealed table without keys, a step killed
// in the middle of its table and resumed, and the compare-and-set a write
// makes. The sealed fixture's proof (a node's database, keys, digests,
// recrypt status) is migrate_backfill_sealed_test.go.

func bodies(t *testing.T, path string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer db.Close()
	rs, err := db.Query(`SELECT body FROM bf_item ORDER BY id`)
	require.NoError(t, err)
	defer rs.Close()
	var out []string
	for rs.Next() {
		var b string
		require.NoError(t, rs.Scan(&b))
		out = append(out, b)
	}
	return out
}

func jobRecords(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer db.Close()
	var n int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM secret_record WHERE name LIKE 'migrate-job.%'`).Scan(&n))
	return n
}

// A data step killed in the middle of a batch is resumed by the next migrate
// at the cursor of the last saved batch, and the file ends as it would have
// had the step run whole.
func TestABackfillKilledMidBatchResumesOnSQLite(t *testing.T) {
	ctx := context.Background()
	want := make([]string, migratetest.Items)
	for i := range want {
		want[i] = fmt.Sprintf("BODY %d", i+1)
	}

	cfg, path := migrateConfig(t)
	kill, seen := 2, 0 // the second batch writes its first row and dies
	_, err := MigrateReport(ctx, cfg, WithMigrations(migratetest.ItemsHistory(migratetest.UpperStep(&kill, &seen))), WithMigrateBatch(3, 0))
	require.ErrorContains(t, err, "killed mid-batch")
	got := bodies(t, path)
	assert.Equal(t, "BODY 4", got[3], "the killed batch wrote its first row")
	assert.Equal(t, "body 5", got[4], "and no more")
	assert.Equal(t, 1, jobRecords(t, path), "the job is kept in the secret plane, at the cursor")

	rows := migrationRows(t, path)
	require.Len(t, rows, 2)
	assert.True(t, rows[0].Applied())
	assert.False(t, rows[1].Applied(), "unfinished until the cursor reaches the end")

	// a node is refused the database meanwhile, and told to resume
	err = func() error {
		_, err := MigrateCheck(ctx, cfg, WithMigrations(migratetest.ItemsHistory(migratetest.UpperStep(&kill, &seen))))
		return err
	}()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeSchemaBehind), "%v", err)
	assert.Contains(t, err.Error(), "upper")

	rep, err := MigrateReport(ctx, cfg, WithMigrations(migratetest.ItemsHistory(migratetest.UpperStep(&kill, &seen))), WithMigrateBatch(3, 0))
	require.NoError(t, err)
	require.Len(t, rep.Applied, 1, "the resumed step")
	assert.Equal(t, want, bodies(t, path), "every body, as after a run that was never killed")
	assert.Equal(t, 0, jobRecords(t, path), "a finished step leaves no job")
	assert.True(t, migrationRows(t, path)[1].Applied())
	assert.Equal(t, 4, seen, "batches: 1, the killed 2, then 2 again and the last (7 rows, 3 to a batch)")
}

// A write names the text it read: a row a live writer changed between the read
// and the write is read again, not clobbered.
func TestABackfillsWriteNamesTheTextItRead(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	var swapped []bool
	step := &domain.Backfill{Step: func(ctx context.Context, b *domain.BackfillBatch) error {
		// a live writer gets to the row first
		if _, err := b.Conn.Exec(ctx, `UPDATE bf_item SET body = 'changed by a node' WHERE id = 'i1'`); err != nil {
			return err
		}
		ok, err := b.Swap(ctx, "bf_item", map[string]any{"id": "i1"}, "body", domain.ColumnText, "body 1", "BODY 1")
		swapped = append(swapped, ok)
		if err != nil {
			return err
		}
		ok, err = b.Swap(ctx, "bf_item", map[string]any{"id": "i2"}, "body", domain.ColumnText, "body 2", "BODY 2")
		swapped = append(swapped, ok)
		b.Done = true
		return err
	}}
	_, err := MigrateReport(ctx, cfg, WithMigrations(migratetest.ItemsHistory(step)))
	require.NoError(t, err)
	assert.Equal(t, []bool{false, true}, swapped)
	got := bodies(t, path)
	assert.Equal(t, "changed by a node", got[0], "the live writer's value stands")
	assert.Equal(t, "BODY 2", got[1])
}

// A data step that reads sealed content, on a database that seals its
// content, with no root key given, is refused before any step of the run is
// applied, naming the step and the flag.
func TestABackfillOnASealedTableNeedsKeysOnSQLite(t *testing.T) {
	ctx := context.Background()
	cfg, path := migrateConfig(t)
	// a database that seals: the content mode record a node puts at its first boot
	db, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	store, err := secsqlite.New(db.DB())
	require.NoError(t, err)
	plane := &secrets.Plane{Store: store, Cipher: domain.IdentityCipher{}, Clock: SystemClock{}}
	_, err = plane.NodePutIf(ctx, domain.NodeContentModeName, domain.ContentModeSealed, "test", 0)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	ran := false
	step := &domain.Backfill{Sealed: []string{"agent"}, Step: func(context.Context, *domain.BackfillBatch) error { ran = true; return nil }}
	_, err = MigrateReport(ctx, cfg, WithMigrations(migratetest.ItemsHistory(step)))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeMigrateNeedsKeys), "%v", err)
	assert.Contains(t, err.Error(), "upper")
	assert.Contains(t, err.Error(), "--master-key-ref")
	assert.False(t, ran)
	assert.Empty(t, migrationRows(t, path), "no step of the run was applied")

	// the same step, naming no sealed table, runs on that database without keys
	ran = false
	step = &domain.Backfill{Step: func(_ context.Context, b *domain.BackfillBatch) error { ran = true; b.Done = true; return nil }}
	_, err = MigrateReport(ctx, cfg, WithMigrations(migratetest.ItemsHistory(step)))
	require.NoError(t, err)
	assert.True(t, ran)
}
