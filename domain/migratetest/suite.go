package migratetest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Database is one database under test, as the suite reaches it: a backend
// on it (as many handles as a test asks for: two migrators of one
// database), what it holds, and the edits a person or a failure would make.
type Database interface {
	// Backend is a new handle on the database.
	Backend(t *testing.T) domain.MigrationBackend
	HasTable(t *testing.T, name string) bool
	HasColumn(t *testing.T, table, column string) bool
	HasIndex(t *testing.T, name string) bool
	// Fix makes the table synth_blocker exist, which the blocked histories'
	// failing statements need (a memory database stops failing them).
	Fix(t *testing.T)
	// DeleteRow and SetAppliedAt edit the version table, as a hand would.
	DeleteRow(t *testing.T, store string, version int)
	SetAppliedAt(t *testing.T, store string, version int, at time.Time)
}

// Harness makes a fresh, empty database for each test.
type Harness struct {
	New func(t *testing.T) Database
}

func migrator(b domain.MigrationBackend) *domain.Migrator {
	return domain.NewMigrator(b, newStepClock(), "test-binary", domain.MigrateOptions{})
}

func rowsOf(t *testing.T, b domain.MigrationBackend) []domain.MigrationRow {
	t.Helper()
	rows, _, err := b.Rows(context.Background())
	require.NoError(t, err)
	return rows
}

// Run is the contract suite: the runner over one backend, every refusal
// with its proof.
func Run(t *testing.T, h Harness) {
	ctx := context.Background()
	runSkew(t, h)

	t.Run("applies a history in order, records each row and is idempotent", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		m := migrator(b)
		rep, err := m.Apply(ctx, Synth())
		require.NoError(t, err)
		require.Len(t, rep.Applied, 3)
		assert.True(t, db.HasTable(t, "synth_item"))
		assert.True(t, db.HasColumn(t, "synth_item", "note"))
		assert.True(t, db.HasIndex(t, "synth_item_note_idx"))

		rows := rowsOf(t, b)
		require.Len(t, rows, 3)
		ms := Synth()
		for i, r := range rows {
			assert.Equal(t, SynthStore, r.Store)
			assert.Equal(t, i+1, r.Version)
			assert.Equal(t, ms[i].Name, r.Name)
			assert.Equal(t, ms[i].Checksum(), r.Checksum)
			assert.Equal(t, ms[i].Kind, r.Kind)
			assert.Equal(t, ms[i].Floor, r.Floor)
			assert.Equal(t, ms[i].Release, r.Release)
			assert.Equal(t, "test-binary", r.Binary)
			assert.False(t, r.StartedAt.IsZero())
			assert.True(t, r.Applied())
			assert.False(t, r.AppliedAt.Before(r.StartedAt))
		}
		state, err := b.State(ctx)
		require.NoError(t, err)
		assert.Equal(t, "v0.0.2", state[domain.MigrationStateRelease], "the release of the last migration applied")

		again, err := m.Apply(ctx, Synth())
		require.NoError(t, err)
		assert.Empty(t, again.Applied, "a second run has nothing to do")
		assert.Len(t, rowsOf(t, b), 3)
		require.NoError(t, m.Check(ctx, Synth()))
	})

	t.Run("a plan prints what would run and writes nothing", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		m := migrator(b)
		plan, err := m.Plan(ctx, Synth())
		require.NoError(t, err)
		require.Len(t, plan.Stores, 1)
		assert.Equal(t, 0, plan.Stores[0].Current)
		assert.Equal(t, 3, plan.Stores[0].Head)
		assert.Len(t, plan.Stores[0].Steps, 3)
		assert.Contains(t, plan.Text(), "ALTER TABLE synth_item ADD COLUMN note")
		assert.Contains(t, plan.Text(), "apply 2 add_note (expand)")

		_, exists, err := b.Rows(ctx)
		require.NoError(t, err)
		assert.False(t, exists, "a plan does not create the version table")
		assert.False(t, db.HasTable(t, "synth_item"), "a plan runs no step")

		// after a run, a plan of the same history is empty
		_, err = m.Apply(ctx, Synth())
		require.NoError(t, err)
		plan, err = m.Plan(ctx, Synth())
		require.NoError(t, err)
		assert.True(t, plan.Empty())
	})

	t.Run("a database behind is reported by Check, naming the command", func(t *testing.T) {
		db := h.New(t)
		m := migrator(db.Backend(t))
		_, err := m.Apply(ctx, Synth()[:2])
		require.NoError(t, err)
		err = m.Check(ctx, Synth())
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeSchemaBehind), "%v", err)
		assert.Contains(t, err.Error(), "arbor admin migrate")
		assert.Contains(t, err.Error(), SynthStore)
	})

	t.Run("a database ahead of the binary is refused", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		m := migrator(b)
		_, err := m.Apply(ctx, Synth())
		require.NoError(t, err)
		for name, op := range map[string]func() error{
			"plan":  func() error { _, err := m.Plan(ctx, Synth()[:2]); return err },
			"apply": func() error { _, err := m.Apply(ctx, Synth()[:2]); return err },
			"check": func() error { return m.Check(ctx, Synth()[:2]) },
		} {
			err := op()
			require.Error(t, err, name)
			assert.True(t, domain.HasCode(err, domain.CodeSchemaAhead), "%s: %v", name, err)
		}
		assert.Len(t, rowsOf(t, b), 3, "nothing was changed")
	})

	t.Run("an edited migration is refused by its checksum", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		m := migrator(b)
		_, err := m.Apply(ctx, Synth())
		require.NoError(t, err)
		for name, op := range map[string]func() error{
			"plan":  func() error { _, err := m.Plan(ctx, SynthEdited()); return err },
			"apply": func() error { _, err := m.Apply(ctx, SynthEdited()); return err },
		} {
			err := op()
			require.Error(t, err, name)
			assert.True(t, domain.HasCode(err, domain.CodeSchemaDiverged), "%s: %v", name, err)
			assert.Contains(t, err.Error(), "version 2")
		}
		assert.Len(t, rowsOf(t, b), 3)
	})

	t.Run("a gap in the database's history is refused", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		m := migrator(b)
		_, err := m.Apply(ctx, Synth())
		require.NoError(t, err)
		db.DeleteRow(t, SynthStore, 2)
		_, err = m.Apply(ctx, Synth())
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeSchemaDiverged), "%v", err)
		assert.Len(t, rowsOf(t, b), 2, "nothing was written")
	})

	t.Run("a version applied before the one under it is refused", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		m := migrator(b)
		_, err := m.Apply(ctx, Synth())
		require.NoError(t, err)
		rows := rowsOf(t, b)
		db.SetAppliedAt(t, SynthStore, 3, rows[1].AppliedAt.Add(-time.Hour))
		_, err = m.Apply(ctx, Synth())
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeSchemaDiverged), "%v", err)
		assert.Contains(t, err.Error(), "before")
	})

	t.Run("a binary whose list has a gap or a reordering is refused before it touches the database", func(t *testing.T) {
		gap := []domain.Migration{Synth()[0], Synth()[2]}
		reordered := []domain.Migration{Synth()[0], Synth()[2], Synth()[1]}
		repeated := []domain.Migration{Synth()[0], Synth()[0]}
		for name, ms := range map[string][]domain.Migration{"gap": gap, "reordered": reordered, "repeated": repeated} {
			db := h.New(t)
			b := db.Backend(t)
			m := migrator(b)
			_, err := m.Apply(ctx, ms)
			require.Error(t, err, name)
			assert.Equal(t, domain.CodeInternal, domain.CodeOf(err), name)
			assert.Contains(t, err.Error(), "migration history of synth", name)
			_, err = m.Plan(ctx, ms)
			require.Error(t, err, name)
			_, exists, err := b.Rows(ctx)
			require.NoError(t, err)
			assert.False(t, exists, "%s: not even the version table", name)
			assert.False(t, db.HasTable(t, "synth_item"), name)
		}
	})

	t.Run("a transactional step that fails midway records nothing and a rerun completes", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		m := migrator(b)
		rep, err := m.Apply(ctx, SynthBlockedTx())
		require.Error(t, err)
		require.Len(t, rep.Applied, 1, "version 1 was applied before it")
		assert.True(t, db.HasTable(t, "synth_item"))
		assert.False(t, db.HasColumn(t, "synth_item", "note"), "the step's first statement is rolled back with its second")
		assert.False(t, db.HasIndex(t, "synth_item_note_idx"), "later steps did not run")
		rows := rowsOf(t, b)
		require.Len(t, rows, 1, "no row for the step that failed")
		assert.Equal(t, 1, rows[0].Version)
		err = m.Check(ctx, SynthBlockedTx())
		assert.True(t, domain.HasCode(err, domain.CodeSchemaBehind), "%v", err)

		db.Fix(t)
		rep, err = m.Apply(ctx, SynthBlockedTx())
		require.NoError(t, err)
		assert.Len(t, rep.Applied, 2)
		assert.True(t, db.HasColumn(t, "synth_item", "note"))
		assert.True(t, db.HasIndex(t, "synth_item_note_idx"))
		assert.Len(t, rowsOf(t, b), 3)
		require.NoError(t, m.Check(ctx, SynthBlockedTx()))
	})

	t.Run("a non-transactional step is recorded unfinished, refuses until resumed, and resumes", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		m := migrator(b)
		rep, err := m.Apply(ctx, SynthBlockedNonTx())
		require.Error(t, err)
		assert.Len(t, rep.Applied, 2)
		assert.True(t, db.HasIndex(t, "synth_item_body_idx"), "a non-transactional step's first statement stays")
		rows := rowsOf(t, b)
		require.Len(t, rows, 3)
		assert.False(t, rows[2].Applied(), "version 3 is recorded, unfinished")
		assert.False(t, rows[2].StartedAt.IsZero())

		err = m.Check(ctx, SynthBlockedNonTx())
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeSchemaBehind), "%v", err)
		assert.Contains(t, err.Error(), "index_note", "the unfinished step is named")
		assert.Contains(t, err.Error(), "did not finish")
		plan, err := m.Plan(ctx, SynthBlockedNonTx())
		require.NoError(t, err)
		assert.True(t, plan.Stores[0].Resume)
		assert.Contains(t, plan.Text(), "resume 3 index_note")

		db.Fix(t)
		rep, err = m.Apply(ctx, SynthBlockedNonTx())
		require.NoError(t, err)
		require.Len(t, rep.Applied, 1)
		rows = rowsOf(t, b)
		require.Len(t, rows, 3)
		assert.True(t, rows[2].Applied())
		assert.Equal(t, 3, rows[2].Version)
		assert.Equal(t, rows[2].StartedAt, rep.Applied[0].StartedAt, "a resumed step keeps the time it began")
		require.NoError(t, m.Check(ctx, SynthBlockedNonTx()))
	})

	t.Run("a data step runs with its SQL in one transaction", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		m := migrator(b)
		rep, err := m.Apply(ctx, SynthData(true))
		require.Error(t, err)
		assert.Len(t, rep.Applied, 2)
		assert.False(t, db.HasColumn(t, "synth_item", "filled"), "the SQL is rolled back with the failed data step")
		assert.Len(t, rowsOf(t, b), 2)

		rep, err = m.Apply(ctx, SynthData(false))
		require.NoError(t, err)
		assert.Len(t, rep.Applied, 1)
		assert.True(t, db.HasColumn(t, "synth_item", "filled"))
		assert.Len(t, rowsOf(t, b), 3)
	})

	t.Run("two migrators: the second is refused while the first holds the lock", func(t *testing.T) {
		db := h.New(t)
		first, second := db.Backend(t), db.Backend(t)
		release, err := first.Lock(ctx)
		require.NoError(t, err)

		_, err = migrator(second).Apply(ctx, Synth())
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeMigrateRunning), "%v", err)
		assert.False(t, db.HasTable(t, "synth_item"), "the refused one applied nothing")
		_, exists, err := second.Rows(ctx)
		require.NoError(t, err)
		assert.False(t, exists)

		_, err = migrator(second).Plan(ctx, Synth())
		require.NoError(t, err, "a plan takes no lock")

		release()
		_, err = migrator(second).Apply(ctx, Synth())
		require.NoError(t, err, "the lock is given back")
		assert.Len(t, rowsOf(t, second), 3)
	})

	t.Run("two migrators at once apply each step once", func(t *testing.T) {
		db := h.New(t)
		const n = 4
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range errs {
			wg.Add(1)
			b := db.Backend(t)
			go func() {
				defer wg.Done()
				_, errs[i] = migrator(b).Apply(ctx, Synth())
			}()
		}
		wg.Wait()
		succeeded := 0
		for _, err := range errs {
			if err == nil {
				succeeded++
				continue
			}
			assert.True(t, domain.HasCode(err, domain.CodeMigrateRunning), "only the lock refuses: %v", err)
		}
		assert.GreaterOrEqual(t, succeeded, 1)
		assert.Len(t, rowsOf(t, db.Backend(t)), 3)
		require.NoError(t, migrator(db.Backend(t)).Check(ctx, Synth()))
	})

	t.Run("the versions are per store", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		m := migrator(b)
		_, err := m.Apply(ctx, Synth())
		require.NoError(t, err)

		plan, err := m.Plan(ctx, Two())
		require.NoError(t, err)
		require.Len(t, plan.Stores, 2)
		assert.Empty(t, plan.Stores[0].Steps, "synth is at its head")
		assert.Len(t, plan.Stores[1].Steps, 2, "other starts at version 1")

		_, err = m.Apply(ctx, Two())
		require.NoError(t, err)
		assert.Len(t, rowsOf(t, b), 5)
		assert.True(t, db.HasColumn(t, "synth_other", "label"))

		// ahead in one store refuses the whole run
		_, err = m.Apply(ctx, append(append([]domain.Migration{}, Synth()[:2]...), Two()[3:]...))
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeSchemaAhead), "%v", err)
	})

	// The node's question (Migrator.Open): is this database at my version?
	// Each refusal is the table of design §5, proved on every backend; none
	// writes anything.
	t.Run("open: a database at the binary's version is accepted", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migrator(b).Apply(ctx, Two())
		require.NoError(t, err)
		v, err := migrator(b).Open(ctx, Two(), "the-database")
		require.NoError(t, err)
		require.Len(t, v.Stores, 2)
		assert.Equal(t, domain.StoreVersion{Store: SynthStore, Found: 3, Wanted: 3}, v.Stores[0])
		assert.Equal(t, domain.StoreVersion{Store: OtherStore, Found: 2, Wanted: 2}, v.Stores[1])
	})

	t.Run("open: a binary that lists no migration versions nothing and accepts any database", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		v, err := migrator(b).Open(ctx, nil, "the-database")
		require.NoError(t, err, "no version table and nothing versioned")
		assert.Empty(t, v.Stores)
		_, err = migrator(b).Apply(ctx, Synth())
		require.NoError(t, err)
		_, err = migrator(b).Open(ctx, nil, "the-database")
		require.NoError(t, err)
	})

	t.Run("open: behind is refused naming the command, the store and both versions", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migrator(b).Apply(ctx, Synth()[:2])
		require.NoError(t, err)
		_, err = migrator(b).Open(ctx, Synth(), "the-database")
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeSchemaBehind), "%v", err)
		assert.Contains(t, err.Error(), "arbor admin migrate")
		assert.Contains(t, err.Error(), SynthStore)
		de := domain.As(err)
		require.NotNil(t, de)
		found := map[string]string{}
		for _, d := range de.Details {
			found[d.Field] = d.Value
		}
		assert.Equal(t, map[string]string{"store": SynthStore, "found": "2", "wanted": "3"}, found)
		assert.Len(t, rowsOf(t, b), 2, "nothing was written")
	})

	t.Run("open: a non-transactional step unfinished is behind and names the step", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migrator(b).Apply(ctx, SynthBlockedNonTx())
		require.Error(t, err)
		_, err = migrator(b).Open(ctx, SynthBlockedNonTx(), "the-database")
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeSchemaBehind), "%v", err)
		assert.Contains(t, err.Error(), "index_note")
		assert.Contains(t, err.Error(), "arbor admin migrate")
	})

	// The bootstrap of an empty database (Migrator.Record, design §2): every
	// migration up to the head recorded as applied, none run, since the head
	// DDL is what made the tables.
	t.Run("record: an empty database gets every row, applied, and the node's open accepts it", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		rep, err := migrator(b).Record(ctx, Two())
		require.NoError(t, err)
		require.Len(t, rep.Applied, 5)
		assert.False(t, db.HasTable(t, "synth_item"), "the SQL is not run: the head DDL made the tables")
		rows := rowsOf(t, b)
		require.Len(t, rows, 5)
		want := Two()
		got := map[string]domain.MigrationRow{}
		for _, r := range rows {
			assert.True(t, r.Applied(), "%s/%d", r.Store, r.Version)
			assert.Equal(t, "test-binary", r.Binary)
			got[r.Store+"/"+r.Name] = r
		}
		for _, m := range want {
			r, ok := got[m.Store+"/"+m.Name]
			require.True(t, ok, "%s/%s", m.Store, m.Name)
			assert.Equal(t, m.Checksum(), r.Checksum, "the binary's own checksum")
			assert.Equal(t, m.Version, r.Version)
			assert.Equal(t, m.Kind, r.Kind)
		}
		state, err := b.State(ctx)
		require.NoError(t, err)
		assert.Equal(t, "v0.0.2", state[domain.MigrationStateRelease])
		_, err = migrator(b).Open(ctx, Two(), "the-database")
		require.NoError(t, err, "a database the bootstrap versioned is at the binary's version")
		require.NoError(t, migrator(b).Check(ctx, Two()))
		again, err := migrator(b).Apply(ctx, Two())
		require.NoError(t, err)
		assert.Empty(t, again.Applied, "and migrate has nothing to do")
	})

	t.Run("record: a database that holds any version row is not bootstrapped", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migrator(b).Apply(ctx, Synth()[:1])
		require.NoError(t, err)
		_, err = migrator(b).Record(ctx, Synth())
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, "internal"), "%v", err)
		assert.Len(t, rowsOf(t, b), 1, "nothing was written")
	})

	t.Run("open: a database with no version table is unversioned and nothing is created", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migrator(b).Open(ctx, Synth(), "the-database")
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeSchemaUnversioned), "%v", err)
		assert.Contains(t, err.Error(), "the-database")
		_, exists, err := b.Rows(ctx)
		require.NoError(t, err)
		assert.False(t, exists, "a check creates no table")
	})

	t.Run("open: ahead past the floor is refused naming the release to run", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migratorWith(b, domain.MigrateOptions{AllowContract: true}).Apply(ctx, SynthContract())
		require.NoError(t, err)
		_, err = migrator(b).Open(ctx, Synth()[:2], "the-database")
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeSchemaAhead), "%v", err)
		assert.Contains(t, err.Error(), "v0.0.3")
		assert.Contains(t, err.Error(), SynthStore)
	})

	t.Run("open: ahead within the floor is accepted and says it is ahead", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migrator(b).Apply(ctx, Synth())
		require.NoError(t, err)
		v, err := migrator(b).Open(ctx, Synth()[:2], "the-database")
		require.NoError(t, err, "version 3's floor is v0.0.1, and this binary is v0.0.2")
		require.Len(t, v.Stores, 1)
		assert.Equal(t, domain.StoreVersion{Store: SynthStore, Found: 3, Wanted: 2, Ahead: true, Floor: "v0.0.1"}, v.Stores[0])
		// migrate itself stays strict: an older binary never claims to have
		// brought a newer database up
		_, err = migrator(b).Plan(ctx, Synth()[:2])
		assert.True(t, domain.HasCode(err, domain.CodeSchemaAhead), "%v", err)
	})

	t.Run("open: ahead with no floor recorded is refused", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migrator(b).Apply(ctx, Two())
		require.NoError(t, err)
		_, err = migrator(b).Open(ctx, append(append([]domain.Migration{}, Synth()...), Two()[3]), "the-database")
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeSchemaAhead), "%v", err)
		assert.Contains(t, err.Error(), OtherStore)
	})

	t.Run("open: a changed checksum, a gap and a reordering are diverged", func(t *testing.T) {
		db := h.New(t)
		b := db.Backend(t)
		_, err := migrator(b).Apply(ctx, Synth())
		require.NoError(t, err)
		_, err = migrator(b).Open(ctx, SynthEdited(), "the-database")
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeSchemaDiverged), "%v", err)
		assert.Contains(t, err.Error(), "version 2")

		rows := rowsOf(t, b)
		db.SetAppliedAt(t, SynthStore, 3, rows[1].AppliedAt.Add(-time.Hour))
		_, err = migrator(b).Open(ctx, Synth(), "the-database")
		assert.True(t, domain.HasCode(err, domain.CodeSchemaDiverged), "%v", err)
		db.SetAppliedAt(t, SynthStore, 3, rows[2].AppliedAt)

		db.DeleteRow(t, SynthStore, 2)
		_, err = migrator(b).Open(ctx, Synth(), "the-database")
		assert.True(t, domain.HasCode(err, domain.CodeSchemaDiverged), "%v", err)
		assert.Len(t, rowsOf(t, b), 2, "nothing was written")
	})
}
