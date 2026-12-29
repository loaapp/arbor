package domain

import (
	"context"
	"time"
)

// Recrypt (docs/2026-12-26-design-content-encryption.md §12, wave C10): the
// command that makes what a scope holds at rest conform to the scope's
// current keys. It re-seals every sealed value under the data key's current
// version, and, when the scope's digest key was replaced (decision D15), it
// re-hashes every keyed ref and state hash under the new generation: the
// blobs move to their new names, and every row, note, archive and sealed
// text that names one follows. It is the only way a digest key is ever
// replaced. This file is its vocabulary; the engine is content/recrypt.

// Codes of the recrypt command.
const (
	// CodeRecryptRunning refuses a call while another node, or another call
	// of this one, holds the scope's lease: retry after the lease (a lease
	// outlives a node that died, by its TTL).
	CodeRecryptRunning = "conflict.recrypt_running"
	// CodeRecryptInUse refuses to retire a key version, or a digest
	// generation, that something at rest still names.
	CodeRecryptInUse = "conflict.recrypt_in_use"
	// CodeRecryptStore refuses a recrypt on a node whose stores cannot be
	// walked by it (the in-memory profile keeps nothing a key outlives), or
	// whose key source or cipher cannot make a new version or generation.
	CodeRecryptStore = "unavailable.recrypt_store"
)

// RecryptRow is the columns of one row a SealedTable's closures read, as
// text, by column name: its key columns and its Extra.
type RecryptRow map[string]string

// SealedKey is a column of a table's primary key. A key is read in order and
// resumed from by a keyset comparison, so each column is compared as its own
// type: Int says the column is an integer, else it is text.
type SealedKey struct {
	Name string
	Int  bool
}

// The PostgreSQL types a sealed column is written back as (SQLite keeps all
// three as text). A column is text unless it says otherwise.
const (
	ColumnText  = ""
	ColumnJSON  = "json"
	ColumnJSONB = "jsonb"
)

// SealedColumn is a column that holds sealed values, or clear text that
// names blobs. A column's text is a sealed text, or JSON with sealed texts
// as string values anywhere in it ("$enc" members, a sealed whole, a
// participant's name), or a ref; the recrypt finds each by what it is, so a
// spec lists columns, not members.
type SealedColumn struct {
	Name string
	// Type is the column's PostgreSQL type: ColumnText, ColumnJSON or
	// ColumnJSONB.
	Type string
	// Class is the class a sealed text found at path of this column of row
	// was sealed under (what the module's decorator passes to Seal and
	// Open). path is the JSON path of the text with its array indexes
	// dropped: "" for the column's whole text (a bare sealed text, or one
	// JSON string), "$enc", "successor.params", "[].name", "[].body". A
	// class "" means the decorator never wrote a sealed text there: the
	// recrypt stops with internal.content_class rather than guess.
	Class func(row RecryptRow, path string) string
	// Homes are the blob homes a clear ref or digest in this column names a
	// blob of (tried in order); nil when the column names none.
	Homes func(row RecryptRow, scope ScopeKey) []string
}

// SealedTable is a table whose rows hold sealed values: how to walk the
// rows of a scope, and where in them the values are. It is how a module
// says what it keeps at rest; the engine over SQL (content/recrypt/sqlplane)
// walks it, in the stores the node has opened, whichever the driver.
type SealedTable struct {
	Name string
	// Key is the table's primary key in scan order.
	Key []SealedKey
	// Extra are the other columns the closures read.
	Extra []string
	// Where is a condition over the table (SQL, with ? for each argument,
	// which the engine numbers for the driver) selecting the rows that may
	// hold a value sealed under scope: a row of a session of the scope, a
	// row of the scope's partition, a row of the scope's app. A row it
	// admits that holds nothing of the scope is left as it is: what a
	// sealed text says of its scope decides, never the selection.
	Where func(scope ScopeKey) (cond string, args []any)
	// Columns are the columns to look in.
	Columns []SealedColumn
	// Unrehashable says the table's rows are named by a keyed digest of a
	// text the node never stored (an approval's command), so a replaced
	// digest key cannot name them again: its rows of the scope are deleted
	// when the digest key is replaced, and made again by the next ask.
	Unrehashable bool
}

// FormTable is a table with a clear column that holds the digest form of a
// text sealed beside it (PIIGuard: an external id, a label, an instance key, a
// note's key), which a replaced digest key of the app's scope makes stale:
// the recrypt opens each sealed text and writes the form the new generation
// gives. It is walked over every row of the app, whichever partition's scope
// the text is sealed under, since the form's digest is the app's.
type FormTable struct {
	Name string
	// Key is the table's primary key in scan order.
	Key []SealedKey
	// Extra are the other columns Rehash reads.
	Extra []string
	// Columns are the columns Rehash may write, and read.
	Columns []SealedColumn
	// Where selects the rows of the app (SQL, ? for each argument).
	Where func(app string) (cond string, args []any)
	// Rehash returns the new text of each column of the row it changes, by
	// column name. open opens a sealed text under the class given (the scope
	// is the text's own); form is the digest form of a text under the app's
	// current digest generation.
	Rehash func(ctx context.Context, row RecryptRow, open func(class, sealed string) (string, error), form func(plain string) (string, error)) (map[string]string, error)
}

// A ModuleRecryptForms is the face of a module that keeps digest forms
// (module.Recrypter's twin): the tables whose forms a replaced digest key
// of the app's scope re-hashes.
type ModuleRecryptForms interface {
	RecryptForms() []FormTable
}

// A ModuleRecrypt is the face of a module that keeps sealed values at rest
// (module.Recrypter): the tables, each with the columns that hold sealed
// values or names of blobs.
type ModuleRecrypt interface {
	RecryptTables() []SealedTable
}

// RecryptRefs renames a ref or a digest to the name the current digest key
// gives its blob. The engine hands one to every plane, so a ref that
// appears inside a sealed text, a note or a column is followed to the blob
// it names, whichever plane found it.
type RecryptRefs interface {
	// NewToken is the new spelling of token ("art_<hex>", or the bare hex
	// digest a state hash is) given the blob it names lives in one of homes:
	// "" when it needs none (no blob of that name is in them, or the blob is
	// named by the current key already). The new blob is written before the
	// answer is given; the old one stays until the sweep.
	NewToken(ctx context.Context, homes []string, token string) (string, error)
}

// RecryptPlan is what one recrypt does to a scope, as the job states it.
type RecryptPlan struct {
	// Version is the data key version values are sealed under afterwards.
	Version int `json:"version"`
	// Digest is the digest key generation refs are named by afterwards;
	// FromDigest the generation before it, 0 when the digest key is not
	// replaced.
	Digest     int `json:"digest"`
	FromDigest int `json:"from_digest,omitempty"`
}

// Replaced says the plan re-hashes: the digest key is a new generation.
func (p RecryptPlan) Replaced() bool { return p.FromDigest != 0 && p.FromDigest != p.Digest }

// The phases of a recrypt job.
const (
	// RecryptPhaseSettle waits for the other nodes' key caches to refresh
	// (a node holds a key for --content-key-ttl), so none still names a
	// ref by the old generation when the walk begins.
	RecryptPhaseSettle = "settle"
	// RecryptPhaseConvert re-seals and re-hashes what it finds.
	RecryptPhaseConvert = "convert"
	// RecryptPhaseVerify walks again and must change nothing; a pass that
	// changes something is followed by another.
	RecryptPhaseVerify = "verify"
	// RecryptPhaseSweep deletes the blobs named by an old generation.
	RecryptPhaseSweep = "sweep"
	// RecryptPhaseDone is a job that has finished.
	RecryptPhaseDone = "done"
)

// RecryptJob is the durable record of one scope's recrypt: the lease one
// node holds while it works, the plan, and where the walk is, so a node that
// stops (or dies) is followed by one that resumes at the cursor. It is a
// node record of the secret plane (domain.NodeSecretNames), written by put
// if the version is the one read, so two nodes never work one scope.
type RecryptJob struct {
	Scope RecryptScope `json:"scope"`
	Plan  RecryptPlan  `json:"plan"`
	Phase string       `json:"phase"`
	// Plane is the index of the plane the walk is in, and Cursor where in
	// it ("" for its start).
	Plane  int    `json:"plane"`
	Cursor string `json:"cursor,omitempty"`
	// Pass counts the passes of the convert and verify phases.
	Pass int `json:"pass"`
	// Holder is the node working, and LeaseUntil when its lease ends.
	Holder     string    `json:"holder,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitempty"`
	// SettleUntil is when the settle phase ends.
	SettleUntil time.Time `json:"settle_until,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Read, Changed and Swept count what the job has done, by plane name,
	// across its restarts; Changed in a verify pass is what made it run again.
	Read    map[string]int64 `json:"read,omitempty"`
	Changed map[string]int64 `json:"changed,omitempty"`
	Swept   map[string]int64 `json:"swept,omitempty"`
	// Changed counted in the current pass, to say whether a verify pass was
	// clean.
	PassChanged int64 `json:"pass_changed,omitempty"`
}

// RecryptScope is the scope a recrypt works on, as an app and a partition.
type RecryptScope struct {
	App       string `json:"app"`
	Partition string `json:"partition,omitempty"`
}

// Key is the content scope the app and partition name: the partition's, or
// the app's when there is none.
func (s RecryptScope) Key() ScopeKey {
	if s.Partition != "" {
		return PartitionScope(s.App, s.Partition)
	}
	return AppScope(s.App)
}

// RecryptCmd is one call of the recrypt: it starts the scope's job, or
// resumes the one it has, and works at most Budget rows.
type RecryptCmd struct {
	App       string `json:"app"`
	Partition string `json:"partition,omitempty"`
	// Rotate makes the scope's next data key version before it starts, so
	// everything is sealed under a new key; ReplaceDigestKey makes the next
	// digest generation, which re-hashes everything. Both apply to a job
	// that is not running; a call that names them while one is, is refused.
	Rotate           bool `json:"rotate,omitempty"`
	ReplaceDigestKey bool `json:"replace_digest_key,omitempty"`
	// Budget is the most rows one call reads (0: the default).
	Budget int `json:"budget,omitempty"`
}

// RecryptAnswer is a call's answer: the job as it stands. Done is a job that
// has finished (its record is removed); a job that has not is resumed by the
// next call, and one waiting for the key caches (Phase settle) answers with
// the time it waits until.
type RecryptAnswer struct {
	Scope   RecryptScope `json:"scope"`
	Plan    RecryptPlan  `json:"plan"`
	Phase   string       `json:"phase"`
	Done    bool         `json:"done"`
	Plane   string       `json:"plane,omitempty"`
	Until   time.Time    `json:"until,omitempty"`
	Read    int64        `json:"read"`
	Changed int64        `json:"changed"`
	Swept   int64        `json:"swept"`
	// Totals are the job's counters by plane across its calls.
	Totals map[string]RecryptCount `json:"totals,omitempty"`
}

// RecryptCount is what one plane has done for a job.
type RecryptCount struct {
	Read    int64 `json:"read"`
	Changed int64 `json:"changed"`
	Swept   int64 `json:"swept,omitempty"`
}

// RecryptStatus is a scope's job and what it holds at rest: how many sealed
// values are sealed under each version of the data key, and how many refs
// each digest generation names, by plane, the survey a retirement is judged
// by.
type RecryptStatus struct {
	Scope RecryptScope `json:"scope"`
	Job   *RecryptJob  `json:"job,omitempty"`
	Keys  RecryptPlan  `json:"keys"`
	Held  RecryptHolds `json:"held"`
	Notes []string     `json:"notes,omitempty"`
}

// RecryptHolds counts what the scope holds at rest by the key that made it:
// Versions the sealed values by data key version, Digests the blobs by the
// generation of the digest key that names them, and Unreadable the values
// that do not open.
type RecryptHolds struct {
	Versions   map[int]int64 `json:"versions"`
	Digests    map[int]int64 `json:"digests,omitempty"`
	Unreadable int64         `json:"unreadable,omitempty"`
}

// RetireCmd destroys a key version, or a digest generation, of a scope that
// nothing at rest names any more.
type RetireCmd struct {
	App       string `json:"app"`
	Partition string `json:"partition,omitempty"`
	// Version is a data key version to retire, Digest a digest key
	// generation; exactly one is set.
	Version int `json:"version,omitempty"`
	Digest  int `json:"digest,omitempty"`
}

// KeyRetirer is a key source that can destroy one version of a scope's data
// key, or one generation of its digest key, keeping the rest (KeySource's
// Destroy removes a whole scope). The built-in envelope cipher and the test
// fake are; a KMS adapter that is not cannot retire.
type KeyRetirer interface {
	RetireVersion(ctx context.Context, scope ScopeKey, version int) error
	RetireDigest(ctx context.Context, scope ScopeKey, generation int) error
}

// KeyForgetter is a content cipher that holds keys in a cache and lets one
// scope's be dropped, so a key just rotated or replaced on this node is used
// at once instead of when the held one expires.
type KeyForgetter interface {
	Forget(scope ScopeKey)
}

// Recrypter is the recrypt command as the edge reaches it.
type Recrypter interface {
	// Do works the scope's job by one bounded call.
	Do(ctx context.Context, cmd RecryptCmd) (RecryptAnswer, error)
	// Status is the scope's job and what it holds.
	Status(ctx context.Context, scope RecryptScope) (RecryptStatus, error)
	// Retire destroys a version or a generation nothing names.
	Retire(ctx context.Context, cmd RetireCmd) error
}

// RecryptEnv is what a plane works with in one call: the scope, the plan,
// the cipher, the follower of refs, and, in a survey, the tally.
type RecryptEnv struct {
	Scope  ScopeKey
	Plan   RecryptPlan
	Cipher ContentCipher
	Refs   RecryptRefs
	// DigestAt is the keyed digest of data under a generation of the scope's
	// digest key (the status survey names a blob by the generation that
	// named it); Generations are those still held, newest first.
	// Pass is the job's pass: 0 is the first, which alone may delete what a
	// replaced digest key cannot name again (SealedTable.Unrehashable).
	Pass        int
	DigestAt    func(ctx context.Context, data []byte, generation int) (string, error)
	Generations []int
	// Survey, when set, makes the call a read: nothing is written and each
	// plane counts what it finds into it (Plane.Step only).
	Survey *RecryptHolds
}

// RecryptResult is a plane's answer to one call: Next is the cursor to
// resume at, "" with Done set when the plane has no more; Read the rows or
// blobs it looked at, Changed those it rewrote (a verify pass that changes
// any is followed by another), Swept the blobs it deleted.
type RecryptResult struct {
	Next    string
	Done    bool
	Read    int
	Changed int
	Swept   int
}

// RecryptPlane is one part of what a scope holds at rest that a recrypt
// walks: the kernel's tables, the blob store, an archive, a module's tables.
// Every call is bounded by its budget (rows or blobs read), idempotent (a
// call repeated, or resumed at a cursor an earlier one handed back, finds
// what it did done) and safe beside a live node: a write is made only to a
// value that is still what was read.
type RecryptPlane interface {
	Name() string
	// Step converts one batch: re-seals what is sealed under an older key
	// version, and, when the plan replaces the digest key, names every ref
	// by the new generation (the new blob is written, the old one kept).
	Step(ctx context.Context, env *RecryptEnv, cursor string, budget int) (RecryptResult, error)
	// Sweep deletes what the old digest generation named, once Step has
	// converted everything: a blob whose name is not its plaintext's digest
	// under the current key.
	Sweep(ctx context.Context, env *RecryptEnv, cursor string, budget int) (RecryptResult, error)
}

// SQLRows is a statement's result.
type SQLRows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close()
}

// SQLConn is the database a node's SQL stores share, as the recrypt reaches
// it: statements with ? for an argument (the driver's own numbering is the
// adapter's), a transaction, and which database it is. SQLite's
// implementation is store/sqlite's, PostgreSQL's store/postgres's.
type SQLConn interface {
	Query(ctx context.Context, q string, args ...any) (SQLRows, error)
	Exec(ctx context.Context, q string, args ...any) (affected int64, err error)
	InTx(ctx context.Context, f func(SQLConn) error) error
	// Postgres says the database is PostgreSQL (jsonb columns are cast).
	Postgres() bool
}

// KernelContentClasses are the classes the kernel's codec seals under
// (content/kernel's), for a plane that finds a sealed text it cannot place
// by a column: an archive file holds the kernel's rows as they were stored,
// and each text opens under exactly one of these.
func KernelContentClasses() []string {
	return []string{"kernel.body", "kernel.state", "kernel.projection", "kernel.params", "kernel.note", "kernel.name", "kernel.successor", "kernel.export"}
}

// SessionContentWhere is a condition over the kernel's session table (SQL,
// ? for each argument) selecting the sessions whose content is sealed under
// scope (ContentScope: an import's origin partition, else its own partition,
// else its app). A module whose rows name a session selects its rows of a
// scope by "session_id IN (SELECT id FROM session WHERE " + cond + ")".
// Only an app's and a partition's scope hold sessions.
func SessionContentWhere(scope ScopeKey) (string, []any) {
	app, partition := scope.App(), scope.Holder()
	if scope.Kind() == ScopePartition {
		return "((origin_app = '' AND app = ? AND partition = ?) OR (origin_app = ? AND origin_partition = ?))",
			[]any{app, partition, app, partition}
	}
	return "((origin_app = '' AND app = ? AND partition = '') OR (origin_app = ? AND origin_partition = ''))",
		[]any{app, app}
}
