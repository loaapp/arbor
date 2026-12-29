// Package kernel is the content codec over the kernel's store
// (docs/2026-12-26-design-content-encryption.md §9): a stateless decorator
// in the shape of store/routed that seals what the kernel's content columns
// hold on every write and opens it on every read, through a
// domain.ContentCipher, under the scope the write states and the row
// carries (D4: no cache, no lookup; the store checks the scope against the
// session row and refuses a mismatch). Wrap is the identity (a node that
// seals nothing); Seal is the codec.
//
// A write that states no scope is refused (conflict.content_scope): a sealed
// node never seals under a key it guessed. What is sealed and what stays
// clear is domain's policy (contentpolicy.go): a value is sealed whole, or
// stored as its clear head (the members a procedure reads) beside the whole
// sealed, so SQL keeps reading what it reads.
//
// It imports domain only. The root wires it over the store it opens and is
// the one place that names a concrete store.
package kernel

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Store is a domain.CoordinationStore whose content passes through a codec.
// Embedding forwards every method the codec has nothing to say about (the
// control ones, Appendix C's ctl); the methods content crosses are written
// out below.
type Store struct {
	domain.CoordinationStore
	k      codec
	sealed bool
}

var _ domain.CoordinationStore = (*Store)(nil)

// Wrap puts the identity codec over inner: nothing is sealed, and a value
// read is the value stored.
func Wrap(inner domain.CoordinationStore) *Store { return &Store{CoordinationStore: inner} }

// Seal puts the sealing codec over inner: every content field is sealed
// under cipher on a write and opened on a read.
func Seal(inner domain.CoordinationStore, cipher domain.ContentCipher) *Store {
	return &Store{CoordinationStore: inner, k: codec{c: cipher}, sealed: true}
}

// WithPIIDetector makes the codec ask det about the control fields it stores
// (an external id, a label's value, an actor's instance key) and store a
// flagged one as its digest form with the sealed text beside it
// (docs/2026-12-26-design-content-encryption.md §14A). Nil, or
// domain.NoPII: nothing is asked. It returns s; the identity codec ignores it.
func (s *Store) WithPIIDetector(det domain.PIIDetector) *Store {
	if s.sealed {
		s.k.pii = det
	}
	return s
}

// Unwrap is the store the codec sits over.
func (s *Store) Unwrap() domain.CoordinationStore { return s.CoordinationStore }

// Sealed reports whether the codec seals (false for Wrap's identity).
func (s *Store) Sealed() bool { return s.sealed }

// ---- sessions -----------------------------------------------------------------------

// CreateSession seals the params, the participants' names, the roots' state
// and projections and the boots' payloads under the session's scope.
func (s *Store) CreateSession(ctx context.Context, ses domain.Session, roots []domain.Agent, boots []domain.Message, bindings []domain.Binding) error {
	if !s.sealed {
		return s.CoordinationStore.CreateSession(ctx, ses, roots, boots, bindings)
	}
	ses, scope, err := s.k.sealSession(ctx, ses)
	if err != nil {
		return err
	}
	_ = scope
	owner := domain.ContentOwnerOf(ses)
	rs := make([]domain.Agent, len(roots))
	// a session states its own scope; what a row of it states beside it is
	// kept, so a store refuses the one that disagrees
	for i, r := range roots {
		o := r.Content
		if o.IsZero() {
			o = owner
		}
		if rs[i], err = s.k.sealAgent(ctx, o, r); err != nil {
			return err
		}
	}
	bs := make([]domain.Message, len(boots))
	for i, b := range boots {
		if b.Content.IsZero() {
			b.Content = owner
		}
		if bs[i], err = s.k.sealMessage(ctx, b); err != nil {
			return err
		}
	}
	return s.CoordinationStore.CreateSession(ctx, ses, rs, bs, bindings)
}

func (s *Store) GetSession(ctx context.Context, id string) (domain.Session, error) {
	ses, err := s.CoordinationStore.GetSession(ctx, id)
	if err != nil || !s.sealed {
		return ses, err
	}
	return s.k.openSession(ctx, ses)
}

// FindSessions opens each session found.
func (s *Store) FindSessions(ctx context.Context, f domain.SessionFilter) ([]domain.Session, error) {
	if s.sealed {
		var err error
		if f, err = s.k.filterAlts(ctx, f); err != nil {
			return nil, err
		}
	}
	out, err := s.CoordinationStore.FindSessions(ctx, f)
	if err != nil || !s.sealed {
		return out, err
	}
	return s.k.openSessions(ctx, out)
}

// ForkSession is a fork of sealed content (fork.go): the codec plans the
// fork over the origin's opened rows, seals each value the rename of ids
// changed, and hands the store those sealed values with the command.
func (s *Store) ForkSession(ctx context.Context, cmd domain.ForkCmd, now time.Time) (domain.Session, error) {
	if !s.sealed {
		return s.CoordinationStore.ForkSession(ctx, cmd, now)
	}
	return s.fork(ctx, cmd, now)
}

// OwedLifecycleCalls opens the successor a call carries and the export of
// an import.
func (s *Store) OwedLifecycleCalls(ctx context.Context, sessionID string, limit int) ([]domain.LifecycleCall, error) {
	calls, err := s.CoordinationStore.OwedLifecycleCalls(ctx, sessionID, limit)
	if err != nil || !s.sealed || len(calls) == 0 {
		return calls, err
	}
	for i, c := range calls {
		if len(c.Successor) == 0 && len(c.Export) == 0 {
			continue
		}
		sc, err := readScope(c.Content, "an owed call of session "+c.Session)
		if err != nil {
			return nil, err
		}
		if calls[i].Successor, err = s.k.openSuccessorCall(ctx, sc, c.Successor); err != nil {
			return nil, err
		}
		if calls[i].Export, err = s.k.openPlain(ctx, sc, classExport, c.Export); err != nil {
			return nil, err
		}
	}
	return calls, nil
}

// ---- actors -----------------------------------------------------------------------------

func (s *Store) ListAgents(ctx context.Context, sessionID string) ([]domain.Agent, error) {
	as, err := s.CoordinationStore.ListAgents(ctx, sessionID)
	if err != nil || !s.sealed {
		return as, err
	}
	return s.k.openAgents(ctx, as)
}

func (s *Store) GetAgent(ctx context.Context, id string) (domain.Agent, error) {
	a, err := s.CoordinationStore.GetAgent(ctx, id)
	if err != nil || !s.sealed {
		return a, err
	}
	return s.k.openAgent(ctx, a)
}

// EnsureRootInstance seals the instance's state and boot.
func (s *Store) EnsureRootInstance(ctx context.Context, inst domain.RootInstance, now time.Time) (domain.Agent, bool, error) {
	if !s.sealed {
		return s.CoordinationStore.EnsureRootInstance(ctx, inst, now)
	}
	var err error
	if inst.Agent, err = s.k.sealAgent(ctx, inst.Content, inst.Agent); err != nil {
		return domain.Agent{}, false, err
	}
	boot := inst.Boot
	boot.Content = inst.Content
	if inst.Boot, err = s.k.sealMessage(ctx, boot); err != nil {
		return domain.Agent{}, false, err
	}
	a, created, err := s.CoordinationStore.EnsureRootInstance(ctx, inst, now)
	if err != nil {
		return a, created, err
	}
	a, err = s.k.openAgent(ctx, a)
	return a, created, err
}

// ---- participants ---------------------------------------------------------------------------

// JoinParticipant seals the participant's name.
func (s *Store) JoinParticipant(ctx context.Context, sessionID string, p domain.Participant, max int) (domain.Participant, error) {
	if !s.sealed {
		return s.CoordinationStore.JoinParticipant(ctx, sessionID, p, max)
	}
	scope, err := scopeOf(p.Content, "a participant")
	if err != nil {
		return p, err
	}
	if ps, err := s.k.sealParticipants(ctx, scope, []domain.Participant{p}); err != nil {
		return p, err
	} else {
		p = ps[0]
	}
	got, err := s.CoordinationStore.JoinParticipant(ctx, sessionID, p, max)
	if err != nil {
		return got, err
	}
	return s.k.openParticipant(ctx, scope, got)
}

func (s *Store) LeaveParticipant(ctx context.Context, sessionID, participantID string, now time.Time) (domain.Participant, error) {
	p, err := s.CoordinationStore.LeaveParticipant(ctx, sessionID, participantID, now)
	return s.openJoined(ctx, sessionID, p, err)
}

func (s *Store) IdentifyParticipant(ctx context.Context, sessionID, participantID, subject string, audience domain.Audience, scopes []string, now time.Time) (domain.Participant, error) {
	p, err := s.CoordinationStore.IdentifyParticipant(ctx, sessionID, participantID, subject, audience, scopes, now)
	return s.openJoined(ctx, sessionID, p, err)
}

// openJoined opens a participant a call returned: it names no scope of its
// own, so the session's is read (a rare call).
func (s *Store) openJoined(ctx context.Context, sessionID string, p domain.Participant, err error) (domain.Participant, error) {
	if err != nil || !s.sealed || !domain.IsSealed(p.Name) {
		return p, err
	}
	ses, err := s.CoordinationStore.GetSession(ctx, sessionID)
	if err != nil {
		return p, err
	}
	return s.k.openParticipant(ctx, domain.ContentScope(ses), p)
}

// ---- the inbox ----------------------------------------------------------------------------------

// InsertMessage seals the message's payload.
func (s *Store) InsertMessage(ctx context.Context, m domain.Message, now time.Time) (int64, bool, error) {
	if !s.sealed {
		return s.CoordinationStore.InsertMessage(ctx, m, now)
	}
	m, err := s.k.sealMessage(ctx, m)
	if err != nil {
		return 0, false, err
	}
	return s.CoordinationStore.InsertMessage(ctx, m, now)
}

func (s *Store) PeekDue(ctx context.Context, agentID string, now time.Time) ([]domain.Message, error) {
	ms, err := s.CoordinationStore.PeekDue(ctx, agentID, now)
	if err != nil || !s.sealed {
		return ms, err
	}
	return s.k.openMessages(ctx, ms)
}

func (s *Store) MessageByID(ctx context.Context, sessionID, id string) (domain.Message, bool, error) {
	m, ok, err := s.CoordinationStore.MessageByID(ctx, sessionID, id)
	if err != nil || !ok || !s.sealed {
		return m, ok, err
	}
	m, err = s.k.openMessage(ctx, m)
	return m, ok, err
}

// ---- bindings -------------------------------------------------------------------------------------

func (s *Store) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	es, err := s.CoordinationStore.StreamBacklog(ctx, q)
	if err != nil || !s.sealed {
		return es, err
	}
	return s.k.openStream(ctx, es)
}

func (s *Store) OutsideSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.OutsideEntry, error) {
	es, err := s.CoordinationStore.OutsideSince(ctx, sessionID, afterPos, limit)
	if err != nil || !s.sealed {
		return es, err
	}
	return s.k.openOutside(ctx, es)
}

// ---- claims -------------------------------------------------------------------------------------------

func (s *Store) openClaim(ctx context.Context, c domain.Claim) (domain.Claim, error) {
	var err error
	if c.Agent, err = s.k.openAgent(ctx, c.Agent); err != nil {
		return c, err
	}
	if c.Due, err = s.k.openMessages(ctx, c.Due); err != nil {
		return c, err
	}
	c.Resume, err = s.k.openSteps(ctx, c.Resume)
	return c, err
}

func (s *Store) ClaimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	c, ok, err := s.CoordinationStore.ClaimAgent(ctx, agentID, node, ttl, now)
	if err != nil || !ok || !s.sealed {
		return c, ok, err
	}
	c, err = s.openClaim(ctx, c)
	return c, ok, err
}

func (s *Store) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	cs, err := s.CoordinationStore.ClaimDue(ctx, node, ttl, limit, now)
	if err != nil || !s.sealed {
		return cs, err
	}
	for i := range cs {
		if cs[i], err = s.openClaim(ctx, cs[i]); err != nil {
			return nil, err
		}
	}
	return cs, nil
}

// ---- steps ------------------------------------------------------------------------------------------------

// CommitStep seals the step's entries, state, projection, send bodies and
// notes under the scope the commit states.
func (s *Store) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	if !s.sealed {
		return s.CoordinationStore.CommitStep(ctx, c, now)
	}
	c, err := s.k.sealCommit(ctx, c)
	if err != nil {
		return err
	}
	return s.CoordinationStore.CommitStep(ctx, c, now)
}

// TallySessions counts the sessions the filter admits, a flagged value found
// by its digest form as FindSessions finds it.
func (s *Store) TallySessions(ctx context.Context, f domain.SessionFilter, q domain.TallyQuery) (domain.SessionTally, error) {
	if s.sealed {
		var err error
		if f, err = s.k.filterAlts(ctx, f); err != nil {
			return domain.SessionTally{}, err
		}
	}
	return s.CoordinationStore.TallySessions(ctx, f, q)
}

// AppendEvents seals the events' payloads.
func (s *Store) AppendEvents(ctx context.Context, sessionID string, events []domain.LedgerEvent, now time.Time) error {
	if !s.sealed {
		return s.CoordinationStore.AppendEvents(ctx, sessionID, events, now)
	}
	evs, err := s.k.sealEvents(ctx, events)
	if err != nil {
		return err
	}
	return s.CoordinationStore.AppendEvents(ctx, sessionID, evs, now)
}

func (s *Store) LoadSteps(ctx context.Context, agentID string, epoch int64) ([]domain.TurnStep, error) {
	ss, err := s.CoordinationStore.LoadSteps(ctx, agentID, epoch)
	if err != nil || !s.sealed {
		return ss, err
	}
	return s.k.openSteps(ctx, ss)
}

// ---- the ledger ----------------------------------------------------------------------------------------------

func (s *Store) LedgerSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	es, err := s.CoordinationStore.LedgerSince(ctx, sessionID, afterPos, limit)
	if err != nil || !s.sealed {
		return es, err
	}
	return s.k.openEntries(ctx, es)
}

func (s *Store) LedgerEvents(ctx context.Context, sessionID string, kinds []string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	es, err := s.CoordinationStore.LedgerEvents(ctx, sessionID, kinds, afterPos, limit)
	if err != nil || !s.sealed {
		return es, err
	}
	return s.k.openEntries(ctx, es)
}

func (s *Store) SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	snaps, err := s.CoordinationStore.SessionSnapshot(ctx, q)
	if err != nil || !s.sealed {
		return snaps, err
	}
	for i := range snaps {
		sn := &snaps[i]
		if sn.Session, err = s.k.openSession(ctx, sn.Session); err != nil {
			return nil, err
		}
		if sn.Agents, err = s.k.openAgents(ctx, sn.Agents); err != nil {
			return nil, err
		}
		if sn.Entries, err = s.k.openEntries(ctx, sn.Entries); err != nil {
			return nil, err
		}
		if sn.Steps, err = s.k.openSteps(ctx, sn.Steps); err != nil {
			return nil, err
		}
		if sn.Events, err = s.k.openEntries(ctx, sn.Events); err != nil {
			return nil, err
		}
		if sn.Wakes, err = s.k.openMessages(ctx, sn.Wakes); err != nil {
			return nil, err
		}
		if sn.Outside, err = s.k.openOutside(ctx, sn.Outside); err != nil {
			return nil, err
		}
	}
	return snaps, nil
}

func (s *Store) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	es, err := s.CoordinationStore.ActorLedger(ctx, sessionID, agentID, from, limit, backward)
	if err != nil || !s.sealed {
		return es, err
	}
	return s.k.openActorEntries(ctx, es)
}
