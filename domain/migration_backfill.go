package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Data steps (docs/2026-12-29-design-migrations.md §7, wave M7). A Backfill is
// the Go step of a migration that works in batches by a cursor: it may read
// and write sealed content only through the key source (BackfillBatch.Rewrite),
// it is resumable (its cursor and lease are a node record of the secret plane,
// as a recrypt job's are), and every write it makes names the text it read
// (BackfillBatch.Swap), so a live writer's row is read again, not clobbered.
// It never changes a key, an algorithm or the digest key (those are the
// recrypt's), and it never renames digest-named content in place.

const (
	// CodeMigrateNeedsKeys is a migration refused because one of its data
	// steps touches a sealed table and the run has no key source: the
	// database seals its content and `arbor admin migrate` was not given the
	// root key the node runs with (--master-key-ref).
	CodeMigrateNeedsKeys = "conflict.migrate_needs_keys"
)

// NodeMigrateJobPrefix is the prefix of the node records that keep a data
// step's cursor and lease (migrate-job.<store>.<version>), one per step.
const NodeMigrateJobPrefix = "migrate-job."

// Backfill is a data step that works in batches.
type Backfill struct {
	// Sealed names the tables (domain.SealedTable names) in which the step
	// reads or writes sealed values. Empty when it touches none: such a step
	// runs without a key source, and BackfillBatch.Rewrite refuses it.
	Sealed []string
	// Step does one batch: it reads the rows past b.Cursor, at most b.Budget
	// of them, changes them (through b.Rewrite and b.Swap), and says where
	// the next batch starts (b.Next) and whether there is one (b.Done). It is
	// idempotent: a row it changed, read again, is left as it is, because a
	// node that dies between a batch's writes and the save of its cursor is
	// followed by a run that does the batch again. It reads its whole batch
	// and closes the rows before it writes: SQLite's connection is one.
	Step func(ctx context.Context, b *BackfillBatch) error
}

// BackfillBatch is one batch of a Backfill.
type BackfillBatch struct {
	// Conn is the database (not inside a transaction: a step opens its own
	// with Conn.InTx where it needs one, never across a batch).
	Conn SQLConn
	// Cursor is where the batch starts ("" for the step's first batch) and
	// Budget the most rows it reads.
	Cursor string
	Budget int
	// Next and Done are what the step answers. Read and Changed are its
	// counts, kept in the job record for the operator.
	Next          string
	Done          bool
	Read, Changed int

	cipher ContentCipher // nil on a database that seals nothing
	sealed bool          // the step declared a sealed table
}

// MigrationJobRegister is the durable register of the data steps' jobs: one
// winner per version of a record, which is the lease (the secret plane's node
// records, as the recrypt's register is).
type MigrationJobRegister interface {
	// Get is a job's value and version; found is false when there is none.
	Get(ctx context.Context, name string) (value string, version int, found bool, err error)
	// Put stores value only when the record is at version (0: none), and
	// answers CodeMigrateRunning when it is not.
	Put(ctx context.Context, name, value string, version int) error
	// Delete removes the record.
	Delete(ctx context.Context, name string) error
}

// BackfillServices is what a run hands its data steps: the database, the
// register of their jobs and the content cipher of the node's key source.
type BackfillServices struct {
	Conn     SQLConn
	Register MigrationJobRegister
	// Sealed says the database holds sealed content (the environment's
	// content mode record); Cipher is what opens and seals it, nil when the
	// run was given no key source.
	Sealed bool
	Cipher ContentCipher
	// Node names this run in a lease.
	Node string
}

// MigrationJob is the record of a data step in flight: where its cursor is
// and who holds it.
type MigrationJob struct {
	Store      string    `json:"store"`
	Version    int       `json:"version"`
	Name       string    `json:"name"`
	Cursor     string    `json:"cursor,omitempty"`
	Batches    int       `json:"batches"`
	Read       int       `json:"read"`
	Changed    int       `json:"changed"`
	Holder     string    `json:"holder,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	StartedAt  time.Time `json:"started_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// MigrationJobName is the register's name for a step's job.
func MigrationJobName(store string, version int) string {
	return NodeMigrateJobPrefix + store + "." + strconv.Itoa(version)
}

// MigrationBackfillBackend is the side of a backend a data step in batches
// needs: its version row begun, and finished, apart from the work between
// (memory, SQLite and Postgres implement it, beside MigrationBackend).
type MigrationBackfillBackend interface {
	// BeginBackfill writes the step's unfinished row, kept if one is there.
	BeginBackfill(ctx context.Context, step MigrationStep) error
	// FinishBackfill marks the row applied (and notes the release).
	FinishBackfill(ctx context.Context, step MigrationStep) error
}

// MigrateNeedsKeys is the refusal of a run whose data step touches sealed
// tables on a database that seals its content, with no key source to open
// them: the step is named, and the run is told to give it the root key the
// node runs with. Nothing of the run is applied.
func MigrateNeedsKeys(m Migration) *Error {
	tables := strings.Join(backfillSealed(m), ", ")
	return Conflict(CodeMigrateNeedsKeys,
		fmt.Sprintf("the %s store's data step %q reads or writes sealed content (%s) and this run has no key source: give `arbor admin migrate` the root key the node runs with (--master-key-ref)", m.Store, m.Name, tables)).
		WithRetryable(false).
		WithDetails(Detail{Field: "store", Code: "store", Message: "the step's store", Value: m.Store},
			Detail{Field: "step", Code: "step", Message: "the data step", Value: m.Name},
			Detail{Field: "sealed", Code: "tables", Message: "the sealed tables it touches", Value: tables},
			Detail{Field: "master_key_ref", Code: "required", Message: "the root key the node runs with"})
}

// sealedText is a sealed text wherever it stands in a column: a whole value
// or a JSON string member. Its alphabet holds no character JSON escapes.
var sealedText = regexp.MustCompile(SealedPrefix + `\.[A-Za-z0-9]+\.[A-Za-z0-9_%-]*\.[A-Za-z0-9_-]+`)

// Rewrite is the content of a column after f changed the plaintext of every
// sealed value in it: each sealed text in text is opened under the scope it
// names and class (the class the store's codec sealed it under), f is given
// its plaintext, and what f returns is sealed under the scope's current key
// version. A step reads no sealed content but through here: the key source
// is the run's own, so a migration neither holds a key nor changes one, and
// a value f leaves as it is comes back sealed anew (a new nonce, the same
// plaintext). On a database that seals nothing text is the content, and f is
// given all of it.
func (b *BackfillBatch) Rewrite(ctx context.Context, text, class string, f func(plaintext []byte) ([]byte, error)) (string, error) {
	if !b.sealed {
		return "", Internal("a data step that names no sealed table reads content through Rewrite: declare the table in Backfill.Sealed", nil)
	}
	if b.cipher == nil {
		out, err := f([]byte(text))
		return string(out), err
	}
	var rerr error
	out := sealedText.ReplaceAllStringFunc(text, func(t string) string {
		if rerr != nil {
			return t
		}
		sv, err := ParseSealed(t)
		if err != nil {
			rerr = err
			return t
		}
		plain, err := b.cipher.Open(ctx, sv.Scope, class, t)
		if err != nil {
			rerr = err
			return t
		}
		next, err := f(plain)
		if err != nil {
			rerr = err
			return t
		}
		sealed, err := b.cipher.Seal(ctx, sv.Scope, class, next)
		if err != nil {
			rerr = err
			return t
		}
		return sealed
	})
	return out, rerr
}

// Swap writes column of the row key names, and only if the column still holds
// old (the text the step read): the compare-and-set of the recrypt plane. It
// reports whether it wrote; false means a live writer changed the row between
// the read and the write, and the row is read again by the next run of the
// step. key is the row's primary key, column by column. colType is the
// column's PostgreSQL type (ColumnText, ColumnJSON, ColumnJSONB).
func (b *BackfillBatch) Swap(ctx context.Context, table string, key map[string]any, column, colType, old, next string) (bool, error) {
	if len(key) == 0 {
		return false, Internal("a swap names the row's key", nil)
	}
	names := make([]string, 0, len(key))
	for k := range key {
		names = append(names, k)
	}
	sort.Strings(names)
	param := "?"
	if b.Conn.Postgres() {
		switch colType {
		case ColumnJSON:
			param = "CAST(? AS json)"
		case ColumnJSONB:
			param = "CAST(? AS jsonb)"
		}
	}
	args := []any{next}
	var where []string
	for _, k := range names {
		where = append(where, k+" = ?")
		args = append(args, key[k])
	}
	where = append(where, "CAST("+column+" AS TEXT) = ?")
	args = append(args, old)
	n, err := b.Conn.Exec(ctx, "UPDATE "+table+" SET "+column+" = "+param+" WHERE "+strings.Join(where, " AND "), args...)
	return n > 0, err
}

func backfillSealed(m Migration) []string {
	if m.Backfill == nil || len(m.Backfill.Sealed) == 0 {
		return nil
	}
	return append([]string(nil), m.Backfill.Sealed...)
}

// ---- the runner's side ------------------------------------------------------------------------

// needsKeys is the first planned data step that touches sealed tables on a
// database that seals and has no cipher: nil when every one can run.
func needsKeys(p *MigrationPlan, svc BackfillServices) *Error {
	if !svc.Sealed || svc.Cipher != nil {
		return nil
	}
	for _, s := range p.Stores {
		for _, m := range s.Steps {
			if m.Backfill != nil && len(m.Backfill.Sealed) > 0 {
				return MigrateNeedsKeys(m)
			}
		}
	}
	return nil
}

func hasBackfill(p *MigrationPlan) bool {
	for _, s := range p.Stores {
		for _, m := range s.Steps {
			if m.Backfill != nil {
				return true
			}
		}
	}
	return false
}

// backfillServices asks the run for its data steps' services, once, and
// refuses a run that cannot serve the plan's steps before any of it is
// applied.
func (m *Migrator) backfillServices(ctx context.Context, p *MigrationPlan) (*BackfillServices, error) {
	if !hasBackfill(p) {
		return nil, nil
	}
	if m.opts.Backfill == nil {
		return nil, Internal("this run has data steps to apply and no services to run them with", nil)
	}
	if _, ok := m.backend.(MigrationBackfillBackend); !ok {
		return nil, Internal("this database's backend cannot run a data step in batches", nil)
	}
	svc, err := m.opts.Backfill(ctx)
	if err != nil {
		return nil, err
	}
	if e := needsKeys(p, svc); e != nil {
		return nil, e
	}
	return &svc, nil
}

// applyBackfill runs a data step in batches: its row begun, its job taken
// (the lease, the cursor), a batch at a time until the step says it is done,
// its job deleted, its row finished. A step that fails gives its lease back
// and leaves its cursor where the last saved batch put it; the next run
// resumes there.
func (m *Migrator) applyBackfill(ctx context.Context, svc *BackfillServices, mig Migration, step MigrationStep) error {
	bb := m.backend.(MigrationBackfillBackend)
	name := MigrationJobName(mig.Store, mig.Version)
	holder := svc.Node
	if holder == "" {
		holder = m.binary
	}
	raw, ver, found, err := svc.Register.Get(ctx, name)
	if err != nil {
		return err
	}
	now := m.clock.Now().UTC()
	job := MigrationJob{Store: mig.Store, Version: mig.Version, Name: mig.Name, StartedAt: now}
	if found {
		if err := json.Unmarshal([]byte(raw), &job); err != nil {
			return Internal("the job record of the data step "+mig.Name+" is not one", err)
		}
		if job.Holder != "" && now.Before(job.LeaseUntil) {
			return MigrateRunning("the data step " + mig.Name + " is held by " + job.Holder + " until " + job.LeaseUntil.Format(time.RFC3339))
		}
	}
	if err := bb.BeginBackfill(ctx, step); err != nil {
		return err
	}
	// saved is the job as the register last took it
	var saved MigrationJob
	put := func(j MigrationJob) error {
		j.UpdatedAt = m.clock.Now().UTC()
		b, err := json.Marshal(j)
		if err != nil {
			return Internal("a data step's job did not encode", err)
		}
		if err := svc.Register.Put(ctx, name, string(b), ver); err != nil {
			return err
		}
		ver++
		saved = j
		return nil
	}
	// giveBack hands the lease back at the cursor the register last took, so
	// the next run resumes at once; a register that is gone takes no more of
	// it, and the lease lapses
	giveBack := func() {
		j := saved
		j.Holder, j.LeaseUntil = "", time.Time{}
		_ = put(j)
	}
	job.Holder, job.LeaseUntil = holder, now.Add(m.opts.BackfillLease)
	if err := put(job); err != nil {
		return err
	}
	cipher := svc.Cipher
	if !svc.Sealed {
		cipher = nil
	}
	for {
		b := &BackfillBatch{Conn: svc.Conn, Cursor: job.Cursor, Budget: m.opts.BackfillBudget, cipher: cipher, sealed: len(mig.Backfill.Sealed) > 0}
		if err := mig.Backfill.Step(ctx, b); err != nil {
			giveBack()
			return fmt.Errorf("data step %s %d %s: %w", mig.Store, mig.Version, mig.Name, err)
		}
		if !b.Done && b.Next == job.Cursor {
			giveBack()
			return Internal(fmt.Sprintf("data step %s %d %s made no progress: a batch that is not the last moves the cursor", mig.Store, mig.Version, mig.Name), nil)
		}
		job.Cursor, job.Batches = b.Next, job.Batches+1
		job.Read, job.Changed = job.Read+b.Read, job.Changed+b.Changed
		job.LeaseUntil = m.clock.Now().UTC().Add(m.opts.BackfillLease)
		if err := put(job); err != nil {
			if !HasCode(err, CodeMigrateRunning) {
				giveBack()
			}
			return err
		}
		if b.Done {
			break
		}
		if err := ctx.Err(); err != nil {
			giveBack()
			return Unavailable("data step "+mig.Name, err)
		}
	}
	// the job first: a run killed between the two starts the step over, which
	// an idempotent step can only do again
	if err := svc.Register.Delete(ctx, name); err != nil {
		return err
	}
	return bb.FinishBackfill(ctx, step)
}
