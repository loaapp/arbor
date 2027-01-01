// Package migratetest is the contract suite of the migration runner's
// backends (domain.MigrationBackend) and the synthetic history it runs over:
// until the baseline (design wave M8) no real store has a migration, so the
// runner is proved on a store of its own, "synth".
package migratetest

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Store names of the synthetic histories.
const (
	SynthStore = "synth"
	OtherStore = "other"
)

// both is a migration's SQL for the two real drivers (and memory, which
// takes the SQLite text).
func both(sqlite, postgres string) map[string]string {
	return map[string]string{domain.DriverSQLite: sqlite, domain.DriverPostgres: postgres, domain.DriverMemory: sqlite}
}

func same(sql string) map[string]string { return both(sql, sql) }

func synthBaseline() domain.Migration {
	return domain.Migration{Store: SynthStore, Version: 1, Name: "baseline", Kind: domain.MigrationBaseline, Release: "v0.0.1",
		SQL: same(`CREATE TABLE synth_item (id TEXT PRIMARY KEY, body TEXT NOT NULL);`)}
}

// Synth is the synthetic store's history: version 1 the baseline (a
// table), 2 an expand (a column), 3 an expand (an index).
func Synth() []domain.Migration {
	return []domain.Migration{
		synthBaseline(),
		{Store: SynthStore, Version: 2, Name: "add_note", Kind: domain.MigrationExpand, Release: "v0.0.2", Floor: "v0.0.1",
			SQL: same(`ALTER TABLE synth_item ADD COLUMN note TEXT;`)},
		{Store: SynthStore, Version: 3, Name: "index_note", Kind: domain.MigrationExpand, Release: "v0.0.2", Floor: "v0.0.1",
			SQL: same(`CREATE INDEX synth_item_note_idx ON synth_item (note);`)},
	}
}

// SynthContract is Synth with version 3 a contract: a database that has it
// needs release v0.0.3 or newer, which the binary Synth()[:2] (release
// v0.0.2) is not.
func SynthContract() []domain.Migration {
	ms := Synth()
	ms[2].Kind = domain.MigrationContract
	ms[2].Release = "v0.0.3"
	ms[2].Floor = "v0.0.3"
	return ms
}

// SynthEdited is Synth with version 2's text changed: a migration edited
// after it was applied.
func SynthEdited() []domain.Migration {
	ms := Synth()
	ms[1].SQL = same(`ALTER TABLE synth_item ADD COLUMN note TEXT DEFAULT 'x';`)
	return ms
}

// SynthBlockedTx is Synth with version 2 failing midway until Fix: its first
// statement works, its second needs the table synth_blocker.
func SynthBlockedTx() []domain.Migration {
	ms := Synth()
	ms[1].SQL = same(`ALTER TABLE synth_item ADD COLUMN note TEXT;
INSERT INTO synth_blocker (id) VALUES (1);`)
	return ms
}

// SynthBlockedNonTx is Synth with version 3 a non-transactional step that
// fails on its second statement until Fix, after its first has taken effect.
func SynthBlockedNonTx() []domain.Migration {
	ms := Synth()
	ms[2].NonTransactional = true
	ms[2].SQL = both(
		`CREATE INDEX IF NOT EXISTS synth_item_body_idx ON synth_item (body);
CREATE INDEX IF NOT EXISTS synth_blocker_idx ON synth_blocker (id);`,
		`CREATE INDEX CONCURRENTLY IF NOT EXISTS synth_item_body_idx ON synth_item (body);
CREATE INDEX CONCURRENTLY IF NOT EXISTS synth_blocker_idx ON synth_blocker (id);`)
	return ms
}

// SynthData is Synth with version 3 a data step beside its SQL: the SQL adds
// a column, the data step writes a row. When fail is set the data step
// writes its row and then fails, so the SQL and the row are rolled back
// together.
func SynthData(fail bool) []domain.Migration {
	ms := Synth()
	ms[2] = domain.Migration{Store: SynthStore, Version: 3, Name: "backfill", Kind: domain.MigrationData, Release: "v0.0.2", Floor: "v0.0.1",
		SQL: same(`ALTER TABLE synth_item ADD COLUMN filled TEXT;`),
		Data: func(ctx context.Context, tx domain.MigrationTx) error {
			if err := tx.Exec(ctx, `INSERT INTO synth_item (id, body) VALUES ('data-1', 'from the data step')`); err != nil {
				return err
			}
			if fail {
				return errors.New("the data step failed")
			}
			return nil
		}}
	return ms
}

// Two is Synth beside a second store with its own history, "other": the
// versions are per store.
func Two() []domain.Migration {
	return append(Synth(),
		domain.Migration{Store: OtherStore, Version: 1, Name: "baseline", Kind: domain.MigrationBaseline,
			SQL: same(`CREATE TABLE synth_other (id TEXT PRIMARY KEY);`)},
		domain.Migration{Store: OtherStore, Version: 2, Name: "add_label", Kind: domain.MigrationExpand,
			SQL: same(`ALTER TABLE synth_other ADD COLUMN label TEXT;`)})
}

// stepClock is a domain.Clock that moves one second at every reading, so
// every time the runner writes is later than the one before.
type stepClock struct {
	mu sync.Mutex
	t  time.Time
}

func newStepClock() *stepClock { return &stepClock{t: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)} }

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(time.Second)
	return c.t
}

// SynthHead is the synthetic store's head DDL, what a fresh database of
// Synth()'s last version is made of, the same text on both drivers: the
// baseline's table with version 2's column and version 3's index folded in.
func SynthHead() string {
	return `CREATE TABLE synth_item (id TEXT PRIMARY KEY, body TEXT NOT NULL, note TEXT);
CREATE INDEX synth_item_note_idx ON synth_item (note);`
}

// SynthFleet is three releases of the synthetic store, one step each: the
// baseline (v0.0.1), an expand that adds a column (v0.0.2, floor v0.0.1: the
// previous release keeps working on it) and a contract that drops it again
// (v0.0.3, floor v0.0.2: a binary older than v0.0.2 is refused, which the
// nodes' check exists to prevent).
func SynthFleet() []domain.Migration {
	return []domain.Migration{
		synthBaseline(),
		{Store: SynthStore, Version: 2, Name: "add_note", Kind: domain.MigrationExpand, Release: "v0.0.2", Floor: "v0.0.1",
			SQL: same(`ALTER TABLE synth_item ADD COLUMN note TEXT;`)},
		{Store: SynthStore, Version: 3, Name: "drop_note", Kind: domain.MigrationContract, Release: "v0.0.3", Floor: "v0.0.2",
			SQL: same(`ALTER TABLE synth_item DROP COLUMN note;`)},
	}
}

// SynthArchive is Synth with version 2 saying the archive format the nodes
// write stays at 24 (the release that bumps the format keeps the previous
// version) and version 3 saying it is 25 now (the next release's step).
func SynthArchive() []domain.Migration {
	ms := Synth()
	ms[1].ArchiveWrite = 24
	ms[1].Release = "v0.0.2"
	ms[2].ArchiveWrite = 25
	ms[2].Release = "v0.0.3"
	ms[2].Floor = "v0.0.2"
	return ms
}

// AsStore is ms with every migration of the store named store instead: a
// synthetic history standing for a real store's (the kernel's), so that the
// node's shape check of that store sees a version row of its own.
func AsStore(ms []domain.Migration, store string) []domain.Migration {
	out := make([]domain.Migration, len(ms))
	copy(out, ms)
	for i := range out {
		out[i].Store = store
	}
	return out
}
