package domain

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Schema releases, skew and the floor (docs/2026-12-29-design-migrations.md
// §6, wave M6).
//
// A schema release is a tag that carries at least one migration; the list
// of them is schema.lock's (its lines name the release each migration
// belongs to, and the root's test ties the lock to the stores' lists, so
// the list read here from the migrations is the lock's). A migration the
// lock still calls "unreleased" belongs to the release the next tag will
// be, which is the newest of all. A patch tag with no migration is no
// release of its own: a binary's schema release is the last of the list it
// carries, never its tag.

// ReleaseUnreleased is the name schema.lock gives the release an untagged
// migration will belong to. It ranks above every named release.
const ReleaseUnreleased = "unreleased"

const (
	// CodeMigrateSkipsRelease is a Postgres migration that would apply the
	// migrations of a release two or more past the database's: a fleet may
	// run adjacent schema releases only, so each release's migrate runs in
	// turn (or --offline, with every node stopped).
	CodeMigrateSkipsRelease = "conflict.migrate_skips_release"
	// CodeMigrateNodesBehind is a contract migration refused while a node
	// older than its floor is registered: it would be refused by the
	// database (and drained) the moment the step ran.
	CodeMigrateNodesBehind = "conflict.migrate_nodes_behind"
	// CodeMigrateNodesRunning is a migration run with --offline while a node
	// is registered: the chain across releases is for a stopped fleet.
	CodeMigrateNodesRunning = "conflict.migrate_nodes_running"
)

// Releases is a binary's schema releases, oldest first; the last may be
// ReleaseUnreleased.
type Releases []string

// ReleasesOf is the schema releases the migrations name: each distinct
// release by semantic version, then ReleaseUnreleased when a migration
// names none. A release a binary cannot read as a version sorts by name,
// before the readable ones.
func ReleasesOf(ms []Migration) Releases {
	seen := map[string]bool{}
	var named Releases
	unreleased := false
	for _, m := range ms {
		switch {
		case m.Release == "" || m.Release == ReleaseUnreleased:
			unreleased = true
		case !seen[m.Release]:
			seen[m.Release] = true
			named = append(named, m.Release)
		}
	}
	sort.Slice(named, func(i, j int) bool { return compareRelease(named[i], named[j]) < 0 })
	if unreleased {
		named = append(named, ReleaseUnreleased)
	}
	return named
}

// Rank is the position of a release in the list, from 0, or -1 for one the
// list does not have (a release newer than the binary's, or none it can
// read). The empty name is the unreleased release.
func (r Releases) Rank(rel string) int {
	if rel == "" {
		rel = ReleaseUnreleased
	}
	for i, x := range r {
		if x == rel {
			return i
		}
	}
	return -1
}

// Top is the binary's schema release: the last of the list.
func (r Releases) Top() string {
	if len(r) == 0 {
		return ""
	}
	return r[len(r)-1]
}

// RegisteredNode is a node something else can see running on a database: in
// the fleet's reflection, or as a connection to Postgres.
type RegisteredNode struct {
	ID string `json:"id"`
	// Release is the schema release the node reports; empty when it reports
	// none (a node too old to say, which is behind any floor).
	Release string `json:"release,omitempty"`
	// Source says where it was seen: "fleet" (the reflection) or "postgres"
	// (a connection's application name).
	Source string `json:"source,omitempty"`
}

// NodeSource lists the nodes registered on the database, for `migrate`'s two
// questions: is a node older than a contract's floor still running, and is
// any node running at all (--offline).
type NodeSource func(ctx context.Context) ([]RegisteredNode, error)

// MigrateSkipsRelease is the refusal of a migrate that would cross two
// releases: the database is at from, the binary would apply to's steps, and
// between are the releases whose migrate comes first.
func MigrateSkipsRelease(from, to string, between []string) *Error {
	return Conflict(CodeMigrateSkipsRelease,
		fmt.Sprintf("the database was last migrated by release %s and this binary would apply release %s's migrations, skipping %s: a fleet runs adjacent schema releases only, so run each release's `arbor admin migrate` in turn, or stop every node and use --offline",
			from, to, strings.Join(between, ", "))).
		WithRetryable(false).
		WithDetails(Detail{Field: "from", Code: "release", Message: "the release the database is at", Value: from},
			Detail{Field: "to", Code: "release", Message: "the release this binary would migrate to", Value: to},
			Detail{Field: "skipped", Code: "release", Message: "the releases in between", Value: strings.Join(between, ",")})
}

// MigrateNodesBehind is the refusal of a contract step while nodes older than
// its floor are registered: floor is the release the step raises the
// database's floor to.
func MigrateNodesBehind(store string, version int, floor string, nodes []RegisteredNode) *Error {
	var parts []string
	for _, n := range nodes {
		rel := n.Release
		if rel == "" {
			rel = "no release reported"
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", n.ID, rel))
	}
	e := Conflict(CodeMigrateNodesBehind,
		fmt.Sprintf("the %s store's migration %d is a contract step: it raises the database's floor to release %s, and these nodes run an older release and would be refused: %s; roll them to %s or newer (GET /v1/admin/nodes), then run it again",
			store, version, floor, strings.Join(parts, ", "), floor)).
		WithRetryable(true)
	details := []Detail{{Field: "floor", Code: "release", Message: "the release the step raises the floor to", Value: floor}}
	for _, n := range nodes {
		details = append(details, Detail{Field: "node", Code: "node", Message: "a node older than the floor", Value: n.ID + "@" + n.Release})
	}
	return e.WithDetails(details...)
}

// MigrateNodesRunning is the refusal of --offline while nodes are registered.
func MigrateNodesRunning(nodes []RegisteredNode) *Error {
	var ids []string
	details := []Detail{}
	for _, n := range nodes {
		ids = append(ids, n.ID)
		details = append(details, Detail{Field: "node", Code: "node", Message: "a node that is registered", Value: n.ID + "@" + n.Release})
	}
	return Conflict(CodeMigrateNodesRunning,
		"--offline is for a stopped fleet, and these nodes are registered: "+strings.Join(ids, ", ")+"; stop them, or run each release's migrate in turn without --offline").
		WithRetryable(true).WithDetails(details...)
}

// releaseOfRow is the release a row says it belongs to, the unreleased one
// for a row that names none.
func releaseOfRow(r MigrationRow) string {
	if r.Release == "" {
		return ReleaseUnreleased
	}
	return r.Release
}

// adjacency refuses a plan that would apply the migrations of a release two
// or more past the one the database was last migrated to. A database that
// holds no applied row (an empty one) is any release's to begin.
func adjacency(rel Releases, rows []MigrationRow, p *MigrationPlan) error {
	dbRank := -1
	dbRelease := ""
	for _, r := range rows {
		if !r.Applied() {
			continue
		}
		if k := rel.Rank(releaseOfRow(r)); k > dbRank {
			dbRank, dbRelease = k, rel[k]
		}
	}
	if dbRank < 0 {
		return nil
	}
	want := -1
	for _, s := range p.Stores {
		for _, m := range s.Steps {
			if k := rel.Rank(m.Release); k > want {
				want = k
			}
		}
	}
	if want-dbRank <= 1 {
		return nil
	}
	return MigrateSkipsRelease(dbRelease, rel[want], append([]string(nil), rel[dbRank+1:want]...))
}

// gate applies what migrate will not do unasked to a plan: a contract step
// is applied only with AllowContract, and then only when no registered node
// is older than its floor; without the flag the store's steps stop before its
// first contract step and the rest are deferred. Offline asks that no node
// be registered at all.
func (m *Migrator) gate(ctx context.Context, rel Releases, rows []MigrationRow, p *MigrationPlan) error {
	if m.opts.Offline {
		nodes, err := m.nodes(ctx)
		if err != nil {
			return err
		}
		if len(nodes) > 0 {
			return MigrateNodesRunning(nodes)
		}
	}
	if !m.opts.AllowContract {
		for i := range p.Stores {
			s := &p.Stores[i]
			for j, st := range s.Steps {
				if st.Kind == MigrationContract {
					s.Deferred = append([]Migration(nil), s.Steps[j:]...)
					s.Steps = s.Steps[:j]
					break
				}
			}
		}
	}
	// what is left to apply must stay within the next release (a deferred
	// contract is not applied, so it does not count)
	if !m.opts.Chain {
		if err := adjacency(rel, rows, p); err != nil {
			return err
		}
	}
	if !m.opts.AllowContract || m.opts.Offline || m.opts.Nodes == nil {
		return nil
	}
	var contracts []Migration
	for _, s := range p.Stores {
		for _, st := range s.Steps {
			if st.Kind == MigrationContract {
				contracts = append(contracts, st)
			}
		}
	}
	if len(contracts) == 0 {
		return nil
	}
	nodes, err := m.nodes(ctx)
	if err != nil {
		return err
	}
	for _, c := range contracts {
		floor := rel.Rank(c.Floor)
		if floor < 0 {
			return Internal(fmt.Sprintf("migration %s/%d (%s) is a contract step whose floor %q is not a release of this binary's history", c.Store, c.Version, c.Name, c.Floor), nil)
		}
		var behind []RegisteredNode
		for _, n := range nodes {
			if k := rel.Rank(n.Release); k < floor {
				behind = append(behind, n)
			}
		}
		if len(behind) > 0 {
			sort.Slice(behind, func(i, j int) bool { return behind[i].ID < behind[j].ID })
			return MigrateNodesBehind(c.Store, c.Version, c.Floor, behind)
		}
	}
	return nil
}

func (m *Migrator) nodes(ctx context.Context) ([]RegisteredNode, error) {
	if m.opts.Nodes == nil {
		return nil, nil
	}
	nodes, err := m.opts.Nodes(ctx)
	if err != nil {
		return nil, fmt.Errorf("migrate: the nodes registered on the database could not be listed: %w", err)
	}
	return nodes, nil
}

// onlyContract reports whether every step is a contract step (a non-empty
// list).
func onlyContract(steps []Migration) bool {
	if len(steps) == 0 {
		return false
	}
	for _, s := range steps {
		if s.Kind != MigrationContract {
			return false
		}
	}
	return true
}

// archiveWriteOf is the archive write version the applied migrations say: the
// value of the newest applied migration that names one (by release, then by
// its place in the list), 0 when none does.
func archiveWriteOf(ms []Migration, rows []MigrationRow) int {
	rel := ReleasesOf(ms)
	applied := map[string]bool{}
	for _, r := range rows {
		if r.Applied() {
			applied[r.Store+"/"+strconv.Itoa(r.Version)] = true
		}
	}
	best, bestRank := 0, -1
	for _, mig := range ms {
		if mig.ArchiveWrite == 0 || !applied[mig.Store+"/"+strconv.Itoa(mig.Version)] {
			continue
		}
		if k := rel.Rank(mig.Release); k >= bestRank {
			best, bestRank = mig.ArchiveWrite, k
		}
	}
	return best
}

// MigrationStateArchiveWrite is the arbor_migration_state key that holds the
// archive format version the nodes write (design §9): the newest applied
// migration's `-- archive-write:`; absent, every node writes its own.
const MigrationStateArchiveWrite = "archive_write_version"

// MigrationStateWriter is a backend that can write one key of the version
// state (arbor_migration_state): the archive write version, which the runner
// derives from the applied rows after a run.
type MigrationStateWriter interface {
	SetState(ctx context.Context, key, value string) error
}

// ArchiveWriteVersion is the archive format version this node may write:
// its own (current) unless the database says a lower one, the version the
// nodes of the previous release can still read (design §9). A database that
// says more than the binary can write is the binary's own version.
func (m *Migrator) ArchiveWriteVersion(ctx context.Context, current int) (int, error) {
	state, err := m.backend.State(ctx)
	if err != nil {
		return 0, err
	}
	v, ok := state[MigrationStateArchiveWrite]
	if !ok || v == "" {
		return current, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, Internal("migration: the archive write version "+strconv.Quote(v)+" is not a number", err)
	}
	return min(n, current), nil
}

// syncArchiveWrite writes the archive write version the applied rows say
// (when a migration names one and the backend keeps state) after a run.
func (m *Migrator) syncArchiveWrite(ctx context.Context, ms []Migration, rows []MigrationRow) error {
	w, ok := m.backend.(MigrationStateWriter)
	if !ok {
		return nil
	}
	want := archiveWriteOf(ms, rows)
	if want == 0 {
		return nil
	}
	state, err := m.backend.State(ctx)
	if err != nil {
		return err
	}
	if state[MigrationStateArchiveWrite] == strconv.Itoa(want) {
		return nil
	}
	return w.SetState(ctx, MigrationStateArchiveWrite, strconv.Itoa(want))
}
