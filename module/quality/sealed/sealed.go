// Package sealed is the content codec over the quality module's store
// (docs/2026-12-26-design-content-encryption.md §9, wave C7, Appendix A.5).
//
// What the module keeps of a case, a run, a replay, a grade and a match is
// one JSON document (the stores' doc column) beside the columns the stores
// filter and order by. A document is stored as its clear head, the members
// a store reads or writes (its columns, its marks, its lease, its status),
// beside the whole of it sealed in "$enc" (class quality.doc:<kind>:<id>),
// so what a reader gets back is the whole, with the head's members taken
// from the head: a store that changes a mark, a status or a lease changes
// the head and the sealed whole is never rewritten. The members a store
// writes after the row exists and that are content (a run's summary, its
// error and its resolved prompts) are sealed where they stand as well, so
// an update carries them sealed and the store applies it unread.
//
// Evals, benchmarks, experiments, monitors, follows and counters stay clear:
// operator-authored (A.5). The prefix files of the cases are blobs in the
// artifact store's quality home of their partition (module/quality.Home).
//
// The scope a row is sealed under is the one its own clear members name,
// so a read finds it without a lookup: a case's origin partition, a replay's
// (its case's), a grade's and a match's partition, a probe run's origin
// partition: the partition's scope, so a partition's erase makes them
// unreadable by destroying its key (owner D16); the row of no partition,
// and an experiment's or a benchmark's run, the app's scope.
//
// It imports domain and the module only.
package sealed

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
)

const encMember = "$enc"

// Heads are the members of each kind of document that stay clear, by JSON
// name (dotted for a nested one), and InPlace the ones sealed where they
// stand as well; the tests hold them to the `content` tags of the structs.
var (
	CaseHead   = []string{"id", "app", "experiment", "benchmark", "holdout", "regression", "origin", "created_at", "created_by"}
	RunHead    = []string{"id", "app", "owner", "holdout", "evals", "status", "created_at", "created_by", "started_at", "done_at", "started_by", "node", "probe.case.origin"}
	RunInPlace = []string{"summary", "error"}
	RunEach    = []string{"resolutions"} // each value sealed where it stands
	ReplayHead = []string{"run", "case", "arm", "app", "partition", "at"}
	GradeHead  = []string{"app", "eval", "version", "session", "slice", "run", "arm", "partition", "source", "matched_at", "at"}
	MatchHead  = []string{"app", "monitor", "eval", "version", "session", "partition", "revision", "ingress", "slice", "matched_at", "trigger", "status", "due_at", "decided_at", "cost_micros", "attempts", "owner", "lease_until"}
)

// Store is a quality.Store whose cases, runs, replays, grades and matches
// pass through a codec. Embedding forwards the rest.
type Store struct {
	quality.Store
	m domain.ModuleSealer
}

var _ quality.Store = (*Store)(nil)

// Wrap puts the codec over inner.
func Wrap(inner quality.Store, m domain.ModuleSealer) *Store { return &Store{Store: inner, m: m} }

// Unwrap is the store the codec sits over.
func (s *Store) Unwrap() quality.Store { return s.Store }

// ---- the document ---------------------------------------------------------------------------

func scopeOf(app, partition string) (domain.ScopeKey, error) {
	if app == "" {
		return "", domain.New(domain.CodeContentScopeMismatch, "a quality row states no app, so its content cannot be placed under a key")
	}
	if partition != "" {
		return domain.PartitionScope(app, partition), nil
	}
	return domain.AppScope(app), nil
}

func pathGet(obj map[string]json.RawMessage, path string) (json.RawMessage, bool) {
	head, rest, nested := strings.Cut(path, ".")
	v, ok := obj[head]
	if !ok || string(v) == "null" {
		return nil, false
	}
	if !nested {
		return v, true
	}
	var sub map[string]json.RawMessage
	if json.Unmarshal(v, &sub) != nil {
		return nil, false
	}
	return pathGet(sub, rest)
}

func pathSet(dst map[string]any, path string, v json.RawMessage) {
	head, rest, nested := strings.Cut(path, ".")
	if !nested {
		dst[head] = v
		return
	}
	sub, _ := dst[head].(map[string]any)
	if sub == nil {
		sub = map[string]any{}
		if old, ok := dst[head].(json.RawMessage); ok { // a member of the whole this one is laid over
			var members map[string]json.RawMessage
			if json.Unmarshal(old, &members) == nil {
				for k, v := range members {
					sub[k] = v
				}
			}
		}
		dst[head] = sub
	}
	pathSet(sub, rest, v)
}

func pathDelete(dst map[string]any, path string) {
	head, rest, nested := strings.Cut(path, ".")
	if !nested {
		delete(dst, head)
		return
	}
	if sub, ok := dst[head].(map[string]any); ok {
		pathDelete(sub, rest)
		return
	}
	if old, ok := dst[head].(json.RawMessage); ok {
		var members map[string]json.RawMessage
		if json.Unmarshal(old, &members) != nil {
			return
		}
		sub := make(map[string]any, len(members))
		for k, v := range members {
			sub[k] = v
		}
		pathDelete(sub, rest)
		dst[head] = sub
	}
}

type doc struct {
	head, inPlace, each []string
}

// seal is v as its clear head beside the sealed whole.
func seal[T any](ctx context.Context, m domain.ModuleSealer, scope domain.ScopeKey, class string, d doc, v T) (T, error) {
	var zero T
	raw, err := json.Marshal(v)
	if err != nil {
		return zero, domain.Internal("quality: a row was not encoded", err)
	}
	var whole map[string]json.RawMessage
	if err := json.Unmarshal(raw, &whole); err != nil {
		return zero, domain.Internal("quality: a row was not encoded", err)
	}
	delete(whole, encMember)
	raw, _ = json.Marshal(whole)
	text, err := m.Seal(ctx, scope, class, string(raw))
	if err != nil {
		return zero, err
	}
	shell := map[string]any{}
	for _, p := range d.head {
		if val, ok := pathGet(whole, p); ok {
			pathSet(shell, p, val)
		}
	}
	for _, p := range d.inPlace {
		if val, ok := pathGet(whole, p); ok {
			if shell[p], err = sealMember(ctx, m, scope, class+"#"+p, val); err != nil {
				return zero, err
			}
		}
	}
	for _, p := range d.each {
		val, ok := pathGet(whole, p)
		if !ok {
			continue
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(val, &members); err != nil {
			return zero, domain.Internal("quality: "+p+" is not an object", err)
		}
		out := make(map[string]json.RawMessage, len(members))
		for k, mv := range members {
			if out[k], err = sealMember(ctx, m, scope, class+"#"+p, mv); err != nil {
				return zero, err
			}
		}
		shell[p] = out
	}
	shell[encMember] = text
	return decode[T](shell)
}

func decode[T any](v any) (T, error) {
	var out T
	b, err := json.Marshal(v)
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	if err != nil {
		return out, domain.Internal("quality: a row was not decoded", err)
	}
	return out, nil
}

// sealMember is the JSON string of val sealed.
func sealMember(ctx context.Context, m domain.ModuleSealer, scope domain.ScopeKey, class string, val json.RawMessage) (json.RawMessage, error) {
	text, err := m.Seal(ctx, scope, class, string(val))
	if err != nil {
		return nil, err
	}
	return json.Marshal(text)
}

func openMember(ctx context.Context, m domain.ModuleSealer, scope domain.ScopeKey, class string, val json.RawMessage) (json.RawMessage, error) {
	var text string
	if err := json.Unmarshal(val, &text); err != nil {
		return nil, domain.New(domain.CodeContentUnsealed, "a stored "+class+" is not sealed on a node that seals its content")
	}
	plain, err := m.Open(ctx, scope, class, text)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(plain), nil
}

// open is the whole a head stands for: the sealed whole with the head's
// members, and the sealed members that were written after it, taken from the
// head.
func open[T any](ctx context.Context, m domain.ModuleSealer, class string, d doc, scopeFor func(T) (domain.ScopeKey, error), v T) (T, error) {
	var zero T
	scope, err := scopeFor(v)
	if err != nil {
		return zero, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return zero, domain.Internal("quality: a row was not encoded", err)
	}
	var shell map[string]json.RawMessage
	if err := json.Unmarshal(raw, &shell); err != nil {
		return zero, domain.Internal("quality: a row was not encoded", err)
	}
	var text string
	if e, ok := shell[encMember]; !ok || json.Unmarshal(e, &text) != nil || text == "" {
		return zero, domain.New(domain.CodeContentUnsealed, "a stored "+class+" is not sealed on a node that seals its content")
	}
	plain, err := m.Open(ctx, scope, class, text)
	if err != nil {
		return zero, err
	}
	var whole map[string]json.RawMessage
	if err := json.Unmarshal([]byte(plain), &whole); err != nil {
		return zero, domain.Internal("quality: a sealed row is not a document", err)
	}
	merged := make(map[string]any, len(whole))
	for k, val := range whole {
		merged[k] = val
	}
	// the head says what the members are now, and a member it leaves out
	// (a mark turned off, a lease let go: omitted when empty) is empty
	for _, p := range d.head {
		if val, ok := pathGet(shell, p); ok {
			pathSet(merged, p, val)
		} else {
			pathDelete(merged, p)
		}
	}
	for _, p := range d.inPlace {
		if val, ok := pathGet(shell, p); !ok {
			pathDelete(merged, p)
		} else {
			if merged[p], err = openMember(ctx, m, scope, class+"#"+p, val); err != nil {
				return zero, err
			}
		}
	}
	for _, p := range d.each {
		val, ok := pathGet(shell, p)
		if !ok {
			continue
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(val, &members); err != nil {
			return zero, domain.New(domain.CodeContentUnsealed, "a stored "+class+" is not sealed on a node that seals its content")
		}
		out := make(map[string]json.RawMessage, len(members))
		for k, mv := range members {
			if out[k], err = openMember(ctx, m, scope, class+"#"+p, mv); err != nil {
				return zero, err
			}
		}
		merged[p] = out
	}
	return decode[T](merged)
}

// ---- the kinds ------------------------------------------------------------------------------

var (
	caseDoc   = doc{head: CaseHead}
	runDoc    = doc{head: RunHead, inPlace: RunInPlace, each: RunEach}
	replayDoc = doc{head: ReplayHead}
	gradeDoc  = doc{head: GradeHead}
	matchDoc  = doc{head: MatchHead}
)

func caseScope(c quality.Case) (domain.ScopeKey, error) { return scopeOf(c.App, c.Origin.Partition) }
func caseClass(c quality.Case) string                   { return "quality.doc:case:" + c.ID }

func runScope(r quality.Run) (domain.ScopeKey, error) {
	if r.Probe != nil {
		return scopeOf(r.App, r.Probe.Case.Origin.Partition)
	}
	return scopeOf(r.App, "")
}
func runClass(r quality.Run) string { return "quality.doc:run:" + r.ID }

func replayScope(r quality.Replay) (domain.ScopeKey, error) {
	app, partition := r.Placed()
	return scopeOf(app, partition)
}
func replayClass(r quality.Replay) string {
	return "quality.doc:replay:" + r.Run + "/" + r.Case + "/" + r.Arm
}

func gradeScope(g quality.Grade) (domain.ScopeKey, error) { return scopeOf(g.App, g.Partition) }
func gradeClass(g quality.Grade) string {
	return "quality.doc:grade:" + g.App + "/" + g.Eval + "/" + g.Key()
}

func matchScope(x quality.Match) (domain.ScopeKey, error) { return scopeOf(x.App, x.Partition) }
func matchClass(x quality.Match) string                   { return "quality.doc:match:" + x.App + "/" + x.Key() }

func (s *Store) sealCase(ctx context.Context, c quality.Case) (quality.Case, error) {
	c = quality.Micro(c).UTC()
	sc, err := caseScope(c)
	if err != nil {
		return c, err
	}
	return seal(ctx, s.m, sc, caseClass(c), caseDoc, c)
}
func (s *Store) openCase(ctx context.Context, c quality.Case) (quality.Case, error) {
	return open(ctx, s.m, caseClass(c), caseDoc, caseScope, c)
}
func (s *Store) openCases(ctx context.Context, cs []quality.Case) ([]quality.Case, error) {
	for i := range cs {
		var err error
		if cs[i], err = s.openCase(ctx, cs[i]); err != nil {
			return nil, err
		}
	}
	return cs, nil
}

func (s *Store) sealRun(ctx context.Context, r quality.Run) (quality.Run, error) {
	r = quality.Micro(r).UTC()
	sc, err := runScope(r)
	if err != nil {
		return r, err
	}
	return seal(ctx, s.m, sc, runClass(r), runDoc, r)
}
func (s *Store) openRun(ctx context.Context, r quality.Run) (quality.Run, error) {
	return open(ctx, s.m, runClass(r), runDoc, runScope, r)
}
func (s *Store) openRuns(ctx context.Context, rs []quality.Run) ([]quality.Run, error) {
	for i := range rs {
		var err error
		if rs[i], err = s.openRun(ctx, rs[i]); err != nil {
			return nil, err
		}
	}
	return rs, nil
}

func (s *Store) openReplay(ctx context.Context, r quality.Replay) (quality.Replay, error) {
	return open(ctx, s.m, replayClass(r), replayDoc, replayScope, r)
}
func (s *Store) openGrades(ctx context.Context, gs []quality.Grade) ([]quality.Grade, error) {
	for i := range gs {
		var err error
		if gs[i], err = open(ctx, s.m, gradeClass(gs[i]), gradeDoc, gradeScope, gs[i]); err != nil {
			return nil, err
		}
	}
	return gs, nil
}
func (s *Store) sealMatch(ctx context.Context, x quality.Match) (quality.Match, error) {
	x = quality.Micro(x).UTC()
	sc, err := matchScope(x)
	if err != nil {
		return x, err
	}
	return seal(ctx, s.m, sc, matchClass(x), matchDoc, x)
}
func (s *Store) openMatches(ctx context.Context, xs []quality.Match) ([]quality.Match, error) {
	for i := range xs {
		var err error
		if xs[i], err = open(ctx, s.m, matchClass(xs[i]), matchDoc, matchScope, xs[i]); err != nil {
			return nil, err
		}
	}
	return xs, nil
}

// ---- cases ----------------------------------------------------------------------------------

func (s *Store) CreateCase(ctx context.Context, c quality.Case) error {
	c, err := s.sealCase(ctx, c)
	if err != nil {
		return err
	}
	return s.Store.CreateCase(ctx, c)
}

func (s *Store) GetCase(ctx context.Context, app, id string) (quality.Case, error) {
	c, err := s.Store.GetCase(ctx, app, id)
	if err != nil {
		return c, err
	}
	return s.openCase(ctx, c)
}

func (s *Store) ListCases(ctx context.Context, app string, f quality.CaseFilter) ([]quality.Case, error) {
	cs, err := s.Store.ListCases(ctx, app, f)
	if err != nil {
		return nil, err
	}
	return s.openCases(ctx, cs)
}

func (s *Store) SetCaseMarks(ctx context.Context, app, id string, k quality.CaseMarks) (quality.Case, error) {
	c, err := s.Store.SetCaseMarks(ctx, app, id, k)
	if err != nil {
		return c, err
	}
	return s.openCase(ctx, c)
}

func (s *Store) CaseAt(ctx context.Context, app, session string, at int64) (quality.Case, bool, error) {
	c, ok, err := s.Store.CaseAt(ctx, app, session, at)
	if err != nil || !ok {
		return c, ok, err
	}
	c, err = s.openCase(ctx, c)
	return c, err == nil, err
}

func (s *Store) ListCasesOfOrigin(ctx context.Context, originApp, partition string) ([]quality.Case, error) {
	cs, err := s.Store.ListCasesOfOrigin(ctx, originApp, partition)
	if err != nil {
		return nil, err
	}
	return s.openCases(ctx, cs)
}

func (s *Store) ListCasesOfSession(ctx context.Context, app, session string) ([]quality.Case, error) {
	cs, err := s.Store.ListCasesOfSession(ctx, app, session)
	if err != nil {
		return nil, err
	}
	return s.openCases(ctx, cs)
}

// ---- runs -----------------------------------------------------------------------------------

func (s *Store) CreateRun(ctx context.Context, r quality.Run) error {
	r, err := s.sealRun(ctx, r)
	if err != nil {
		return err
	}
	return s.Store.CreateRun(ctx, r)
}

func (s *Store) GetRun(ctx context.Context, app, id string) (quality.Run, error) {
	r, err := s.Store.GetRun(ctx, app, id)
	if err != nil {
		return r, err
	}
	return s.openRun(ctx, r)
}

func (s *Store) ListRuns(ctx context.Context, app string, f quality.RunFilter) ([]quality.Run, error) {
	rs, err := s.Store.ListRuns(ctx, app, f)
	if err != nil {
		return nil, err
	}
	return s.openRuns(ctx, rs)
}

func (s *Store) ListProbeRunsOfSession(ctx context.Context, app, session string) ([]quality.Run, error) {
	rs, err := s.Store.ListProbeRunsOfSession(ctx, app, session)
	if err != nil {
		return nil, err
	}
	return s.openRuns(ctx, rs)
}

func (s *Store) ListProbeRunsOfOrigin(ctx context.Context, originApp, partition string) ([]quality.Run, error) {
	rs, err := s.Store.ListProbeRunsOfOrigin(ctx, originApp, partition)
	if err != nil {
		return nil, err
	}
	return s.openRuns(ctx, rs)
}

// UpdateRun carries the content an update writes (the summary, the error,
// the resolved prompts) sealed, to be applied by the store unread; the run it
// returns is opened. The run's scope is not known to the update (a run's
// probe is its own), so it is read from the stored head first.
func (s *Store) UpdateRun(ctx context.Context, app, id string, u quality.RunUpdate) (quality.Run, error) {
	if u.Summary == nil && u.Error == nil && u.Resolutions == nil {
		r, err := s.Store.UpdateRun(ctx, app, id, u)
		if err != nil {
			return r, err
		}
		return s.openRun(ctx, r)
	}
	cur, err := s.Store.GetRun(ctx, app, id)
	if err != nil {
		return quality.Run{}, err
	}
	scope, err := runScope(cur)
	if err != nil {
		return quality.Run{}, err
	}
	class := runClass(cur)
	if u.Summary != nil {
		v, err := sealMember(ctx, s.m, scope, class+"#summary", u.Summary)
		if err != nil {
			return quality.Run{}, err
		}
		u.Summary = v
	}
	if u.Error != nil {
		raw, _ := json.Marshal(*u.Error)
		v, err := sealMember(ctx, s.m, scope, class+"#error", raw)
		if err != nil {
			return quality.Run{}, err
		}
		var text string
		_ = json.Unmarshal(v, &text)
		u.Error = &text
	}
	if u.Resolutions != nil {
		out := make(map[string]json.RawMessage, len(u.Resolutions))
		for k, val := range u.Resolutions {
			if out[k], err = sealMember(ctx, s.m, scope, class+"#resolutions", val); err != nil {
				return quality.Run{}, err
			}
		}
		u.Resolutions = out
	}
	r, err := s.Store.UpdateRun(ctx, app, id, u)
	if err != nil {
		return r, err
	}
	return s.openRun(ctx, r)
}

// ---- replays --------------------------------------------------------------------------------

func (s *Store) PutReplay(ctx context.Context, r quality.Replay) error {
	r = quality.Micro(r).UTC()
	sc, err := replayScope(r)
	if err != nil {
		return err
	}
	r, err = seal(ctx, s.m, sc, replayClass(r), replayDoc, r)
	if err != nil {
		return err
	}
	return s.Store.PutReplay(ctx, r)
}

func (s *Store) GetReplay(ctx context.Context, run, caseID, arm string) (quality.Replay, error) {
	r, err := s.Store.GetReplay(ctx, run, caseID, arm)
	if err != nil {
		return r, err
	}
	return s.openReplay(ctx, r)
}

func (s *Store) ListReplays(ctx context.Context, run string) ([]quality.Replay, error) {
	rs, err := s.Store.ListReplays(ctx, run)
	if err != nil {
		return nil, err
	}
	for i := range rs {
		if rs[i], err = s.openReplay(ctx, rs[i]); err != nil {
			return nil, err
		}
	}
	return rs, nil
}

// ---- grades ---------------------------------------------------------------------------------

func (s *Store) PutGrade(ctx context.Context, g quality.Grade) error {
	g = quality.Micro(g).UTC()
	sc, err := gradeScope(g)
	if err != nil {
		return err
	}
	g, err = seal(ctx, s.m, sc, gradeClass(g), gradeDoc, g)
	if err != nil {
		return err
	}
	return s.Store.PutGrade(ctx, g)
}

func (s *Store) ListGrades(ctx context.Context, app, eval string, f quality.GradeFilter) ([]quality.Grade, error) {
	gs, err := s.Store.ListGrades(ctx, app, eval, f)
	if err != nil {
		return nil, err
	}
	return s.openGrades(ctx, gs)
}

func (s *Store) ListGradesOfPartition(ctx context.Context, app, partition string, sessions []string) ([]quality.Grade, error) {
	gs, err := s.Store.ListGradesOfPartition(ctx, app, partition, sessions)
	if err != nil {
		return nil, err
	}
	return s.openGrades(ctx, gs)
}

// ---- matches --------------------------------------------------------------------------------

func (s *Store) AddMatch(ctx context.Context, x quality.Match) (bool, error) {
	x, err := s.sealMatch(ctx, x)
	if err != nil {
		return false, err
	}
	return s.Store.AddMatch(ctx, x)
}

func (s *Store) UpdateMatch(ctx context.Context, x quality.Match) error {
	x, err := s.sealMatch(ctx, x)
	if err != nil {
		return err
	}
	return s.Store.UpdateMatch(ctx, x)
}

func (s *Store) ListMatches(ctx context.Context, app string, f quality.MatchFilter) ([]quality.Match, error) {
	xs, err := s.Store.ListMatches(ctx, app, f)
	if err != nil {
		return nil, err
	}
	return s.openMatches(ctx, xs)
}

func (s *Store) ClaimDue(ctx context.Context, node string, now, until time.Time, limit int) ([]quality.Match, error) {
	xs, err := s.Store.ClaimDue(ctx, node, now, until, limit)
	if err != nil {
		return nil, err
	}
	return s.openMatches(ctx, xs)
}
