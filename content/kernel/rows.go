package kernel

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// ---- an actor -------------------------------------------------------------------

// sealAgent returns a with its content sealed under owner's scope and
// Content set to owner (the row's own: the store checks it against the
// session row).
func (k codec) sealAgent(ctx context.Context, owner domain.ContentOwner, a domain.Agent) (domain.Agent, error) {
	scope, err := scopeOf(owner, "an actor's state")
	if err != nil {
		return a, err
	}
	a.Content = owner
	if a, err = k.sealInstanceKey(ctx, scope, a); err != nil {
		return a, err
	}
	if a.State, _, err = k.sealPlain(ctx, scope, classState, a.State, false); err != nil {
		return a, err
	}
	if a.Projection, err = k.sealProjection(ctx, scope, a.Projection); err != nil {
		return a, err
	}
	a.InitialProjection, err = k.sealProjection(ctx, scope, a.InitialProjection)
	return a, err
}

func (k codec) openAgent(ctx context.Context, a domain.Agent) (domain.Agent, error) {
	if len(a.State) == 0 && len(a.Projection) == 0 && len(a.InitialProjection) == 0 && a.InstanceKeySealed == "" {
		return a, nil
	}
	scope, err := readScope(a.Content, "actor "+a.ID)
	if err != nil {
		return a, err
	}
	if a, err = k.openInstanceKey(ctx, scope, a); err != nil {
		return a, err
	}
	if a.State, err = k.openPlain(ctx, scope, classState, a.State); err != nil {
		return a, err
	}
	if a.Projection, err = k.openProjection(ctx, scope, a.Projection); err != nil {
		return a, err
	}
	a.InitialProjection, err = k.openProjection(ctx, scope, a.InitialProjection)
	return a, err
}

func (k codec) openAgents(ctx context.Context, as []domain.Agent) ([]domain.Agent, error) {
	for i := range as {
		a, err := k.openAgent(ctx, as[i])
		if err != nil {
			return nil, err
		}
		as[i] = a
	}
	return as, nil
}

// ---- a message ------------------------------------------------------------------

// validTerminateReason refuses a terminate's reason that is not a bounded
// code: it stays clear in the payload's head (the close reads it), so it is
// control vocabulary, never prose (§7).
func validTerminateReason(raw json.RawMessage) error {
	var p struct {
		Reason json.RawMessage `json:"reason"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil || len(p.Reason) == 0 {
		return nil
	}
	var r string
	if json.Unmarshal(p.Reason, &r) != nil {
		return nil
	}
	if len(r) > 256 || containsNewline(r) {
		return domain.Invalid("a terminate's reason is a code of at most 256 bytes and one line: say more in another member",
			domain.FieldDetail("reason", "format.reason", "at most 256 bytes, no newline"))
	}
	return nil
}

func containsNewline(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' || s[i] == '\r' {
			return true
		}
	}
	return false
}

func (k codec) sealMessage(ctx context.Context, m domain.Message) (domain.Message, error) {
	scope, err := scopeOf(m.Content, "a message")
	if err != nil {
		return m, err
	}
	if m.Kind == domain.KindTerminate {
		if err := validTerminateReason(m.Payload); err != nil {
			return m, err
		}
	}
	m.Payload, _, err = k.sealPayload(ctx, scope, domain.RecordMessage, string(m.Kind), m.Payload)
	return m, err
}

// openMessage opens a message read from the store; the message's own
// scope names the key.
func (k codec) openMessage(ctx context.Context, m domain.Message) (domain.Message, error) {
	if len(m.Payload) == 0 {
		return m, nil
	}
	scope, err := readScope(m.Content, "message "+m.ID)
	if err != nil {
		return m, err
	}
	if m.Kind == domain.KindUndeliverable {
		m.Payload, err = k.openUndeliverable(ctx, scope, m.Payload)
		return m, err
	}
	m.Payload, err = k.openPayload(ctx, scope, domain.RecordMessage, string(m.Kind), m.Payload)
	return m, err
}

// openUndeliverable opens a bounce: its own members are control, and the
// payload of the message that bounced sits in it as stored.
func (k codec) openUndeliverable(ctx context.Context, scope domain.ScopeKey, raw json.RawMessage) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return raw, nil
	}
	for n := range obj {
		switch n {
		case "reason", "to", "id", "kind", "payload":
		default:
			return nil, domain.New(domain.CodeContentUnsealed, "a bounce carries a member the store does not write: "+n)
		}
	}
	inner, ok := obj["payload"]
	if !ok || len(inner) == 0 {
		return raw, nil
	}
	var kind string
	_ = json.Unmarshal(obj["kind"], &kind)
	opened, err := k.openPayload(ctx, scope, domain.RecordMessage, kind, inner)
	if err != nil {
		return nil, err
	}
	obj["payload"] = opened
	return json.Marshal(obj)
}

func (k codec) openMessages(ctx context.Context, ms []domain.Message) ([]domain.Message, error) {
	for i := range ms {
		m, err := k.openMessage(ctx, ms[i])
		if err != nil {
			return nil, err
		}
		ms[i] = m
	}
	return ms, nil
}

// ---- a step -----------------------------------------------------------------------

func (k codec) openStep(ctx context.Context, st domain.TurnStep) (domain.TurnStep, error) {
	if len(st.Entries) == 0 && len(st.Notes) == 0 && len(st.Projection) == 0 {
		return st, nil
	}
	scope, err := readScope(st.Content, "step of "+st.AgentID)
	if err != nil {
		return st, err
	}
	if st.Entries, err = k.openPlain(ctx, scope, classBody, st.Entries); err != nil {
		return st, err
	}
	if st.Notes, err = k.openNotes(ctx, scope, st.Notes); err != nil {
		return st, err
	}
	st.Projection, err = k.openProjection(ctx, scope, st.Projection)
	return st, err
}

func (k codec) openSteps(ctx context.Context, ss []domain.TurnStep) ([]domain.TurnStep, error) {
	for i := range ss {
		st, err := k.openStep(ctx, ss[i])
		if err != nil {
			return nil, err
		}
		ss[i] = st
	}
	return ss, nil
}

// sealCommit seals what a commit stores: the entries (a blob, named by the
// keyed digest), the notes, the state, the projection, each send's body
// (a blob when it is an outside entry) and the actors a spawn creates.
func (k codec) sealCommit(ctx context.Context, c domain.StepCommit) (domain.StepCommit, error) {
	if c.SessionID == "" {
		return c, domain.New(domain.CodeContentScopeMismatch, "a commit names no session: a sealed node refuses content it cannot place under a key").WithRetryable(false)
	}
	scope, err := scopeOf(c.Content, "a commit")
	if err != nil {
		return c, err
	}
	if len(c.Out.Labels) > 0 {
		if c, err = k.sealCommitLabels(ctx, scope, c.Content.App, c); err != nil {
			return c, err
		}
	}
	out := c.Out
	if out.Recorded, c.EntriesDigest, err = k.sealPlain(ctx, scope, classBody, out.Recorded, true); err != nil {
		return c, err
	}
	if out.Notes, err = k.sealNotes(ctx, scope, out.Notes); err != nil {
		return c, err
	}
	if out.State, _, err = k.sealPlain(ctx, scope, classState, out.State, false); err != nil {
		return c, err
	}
	if out.Projection, err = k.sealProjection(ctx, scope, out.Projection); err != nil {
		return c, err
	}
	if len(out.Send) > 0 {
		sends := make([]domain.Send, len(out.Send))
		for i, s := range out.Send {
			if sends[i], err = k.sealSend(ctx, c.Content, scope, s); err != nil {
				return c, err
			}
		}
		out.Send = sends
	}
	c.Out = out
	return c, nil
}

func (k codec) sealSend(ctx context.Context, owner domain.ContentOwner, scope domain.ScopeKey, s domain.Send) (domain.Send, error) {
	var err error
	if len(s.Body) > 0 {
		if s.To == domain.ToNoOne {
			// a published fact: the store writes it as a ledger event, by the
			// event's rule (a park or an unpark is control, which a fork reads
			// to decide whether the copy is parked)
			s.Body, s.Digest, err = k.sealPayload(ctx, scope, domain.RecordEvent, s.Type, s.Body)
		} else if s.To.IsOutside() {
			s.Body, s.Digest, err = k.sealPayload(ctx, scope, domain.RecordOutbox, s.Type, s.Body)
		} else {
			if s.Type == string(domain.KindTerminate) {
				if err = validTerminateReason(s.Body); err != nil {
					return s, err
				}
			}
			s.Body, _, err = k.sealPayload(ctx, scope, domain.RecordMessage, s.Type, s.Body)
		}
		if err != nil {
			return s, err
		}
	}
	if s.Spawn != nil {
		sp := *s.Spawn
		if sp.Agent, err = k.sealAgent(ctx, owner, sp.Agent); err != nil {
			return s, err
		}
		s.Spawn = &sp
	}
	return s, nil
}

// ---- events -------------------------------------------------------------------------

func (k codec) sealEvents(ctx context.Context, events []domain.LedgerEvent) ([]domain.LedgerEvent, error) {
	out := make([]domain.LedgerEvent, len(events))
	for i, e := range events {
		scope, err := scopeOf(e.Content, "an event")
		if err != nil {
			return nil, err
		}
		out[i] = e
		if out[i].Payload, _, err = k.sealPayload(ctx, scope, domain.RecordEvent, e.Kind, e.Payload); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ---- a session ------------------------------------------------------------------------

func participantHead() []string { return domain.FieldHead("Session.Participants") }

func (k codec) sealParticipants(ctx context.Context, scope domain.ScopeKey, ps []domain.Participant) ([]domain.Participant, error) {
	if len(ps) == 0 {
		return ps, nil
	}
	out := make([]domain.Participant, len(ps))
	for i, p := range ps {
		out[i] = p
		if p.Name != "" && !domain.IsSealed(p.Name) {
			text, err := k.c.Seal(ctx, scope, className, []byte(p.Name))
			if err != nil {
				return nil, err
			}
			out[i].Name = text
		}
	}
	return out, nil
}

func (k codec) openParticipant(ctx context.Context, scope domain.ScopeKey, p domain.Participant) (domain.Participant, error) {
	if p.Name == "" || !domain.IsSealed(p.Name) {
		return p, nil
	}
	b, err := k.c.Open(ctx, scope, className, p.Name)
	if err != nil {
		return p, err
	}
	p.Name = string(b)
	return p, nil
}

// sealOutcome stores an outcome as its clear head beside the sealed whole
// (summary, artifacts and the successor's params never in clear).
func (k codec) sealOutcome(ctx context.Context, scope domain.ScopeKey, o *domain.Outcome) (*domain.Outcome, error) {
	if o == nil || o.Enc != "" {
		return o, nil
	}
	plain, err := json.Marshal(o)
	if err != nil {
		return nil, domain.Internal("an outcome was not encoded", err)
	}
	text, err := k.c.Seal(ctx, scope, classBody, plain)
	if err != nil {
		return nil, err
	}
	out := &domain.Outcome{Status: o.Status, EndReason: o.EndReason, Enc: text}
	if o.Successor != nil {
		sp := &domain.SuccessorSpec{Labels: o.Successor.Labels}
		if len(o.Successor.Params) > 0 {
			if sp.Params, err = k.whole(ctx, scope, classSuccessor, o.Successor.Params); err != nil {
				return nil, err
			}
		}
		out.Successor = sp
	}
	return out, nil
}

func (k codec) openOutcome(ctx context.Context, scope domain.ScopeKey, o *domain.Outcome) (*domain.Outcome, error) {
	if o == nil {
		return nil, nil
	}
	if o.Enc == "" {
		if o.Summary != "" || len(o.Artifacts) > 0 || (o.Successor != nil && len(o.Successor.Params) > 0) {
			return nil, domain.New(domain.CodeContentUnsealed, "an outcome's summary is stored in clear where only a sealed one is admitted")
		}
		return o, nil
	}
	b, err := k.c.Open(ctx, scope, classBody, o.Enc)
	if err != nil {
		return nil, err
	}
	var whole domain.Outcome
	if err := json.Unmarshal(b, &whole); err != nil {
		return nil, domain.Internal("a stored outcome is not an outcome", err)
	}
	// the head a store may have rewritten wins over the sealed copy
	whole.Status, whole.EndReason = o.Status, o.EndReason
	if whole.Successor != nil && o.Successor != nil && o.Successor.Labels != nil {
		whole.Successor.Labels = o.Successor.Labels
	}
	return &whole, nil
}

// sealSession seals what a session row holds; the session's own content
// owner is the scope.
func (k codec) sealSession(ctx context.Context, s domain.Session) (domain.Session, domain.ScopeKey, error) {
	owner := domain.ContentOwnerOf(s)
	scope, err := scopeOf(owner, "a session")
	if err != nil {
		return s, "", err
	}
	if len(s.Params) > 0 {
		var head []string
		head = append(head, domain.FieldHead("Definition.Params")...)
		if s.Params, err = k.sealHead(ctx, scope, classParams, s.Params, head, nil, nil); err != nil {
			return s, "", err
		}
	}
	if s.Participants, err = k.sealParticipants(ctx, scope, s.Participants); err != nil {
		return s, "", err
	}
	if s.Outcome, err = k.sealOutcome(ctx, scope, s.Outcome); err != nil {
		return s, "", err
	}
	s, err = k.sealControl(ctx, scope, s)
	return s, scope, err
}

func (k codec) openSession(ctx context.Context, s domain.Session) (domain.Session, error) {
	if len(s.Params) == 0 && len(s.Participants) == 0 && s.Outcome == nil && s.ExternalSealed == "" && len(s.LabelSealed) == 0 {
		return s, nil
	}
	scope := domain.ContentScope(s)
	s, err := k.openControl(ctx, scope, s)
	if err != nil {
		return s, err
	}
	if len(s.Params) > 0 {
		if s.Params, err = k.openHead(ctx, scope, classParams, s.Params, nil, false, false); err != nil {
			return s, err
		}
	}
	if len(s.Participants) > 0 {
		ps := make([]domain.Participant, len(s.Participants))
		for i, p := range s.Participants {
			if ps[i], err = k.openParticipant(ctx, scope, p); err != nil {
				return s, err
			}
		}
		s.Participants = ps
	}
	s.Outcome, err = k.openOutcome(ctx, scope, s.Outcome)
	return s, err
}

func (k codec) openSessions(ctx context.Context, ss []domain.Session) ([]domain.Session, error) {
	for i := range ss {
		s, err := k.openSession(ctx, ss[i])
		if err != nil {
			return nil, err
		}
		ss[i] = s
	}
	return ss, nil
}

// ---- the ledger's rows ------------------------------------------------------------------

// openEntry opens one row of the session ledger by the kind of row it is.
func (k codec) openEntry(ctx context.Context, e domain.LedgerEntry) (domain.LedgerEntry, error) {
	if e.Step != nil {
		st, err := k.openStep(ctx, *e.Step)
		if err != nil {
			return e, err
		}
		e.Step = &st
	}
	if len(e.Payload) == 0 {
		return e, nil
	}
	scope, err := readScope(e.Content, "ledger row")
	if err != nil {
		return e, err
	}
	switch e.Entry {
	case "message", "processed", domain.EntryWithdrawn:
		if e.Kind == string(domain.KindUndeliverable) {
			e.Payload, err = k.openUndeliverable(ctx, scope, e.Payload)
		} else {
			e.Payload, err = k.openPayload(ctx, scope, domain.RecordMessage, e.Kind, e.Payload)
		}
	case "outbox":
		e.Payload, err = k.openPayload(ctx, scope, domain.RecordOutbox, e.Kind, e.Payload)
	case "event":
		e.Payload, err = k.openPayload(ctx, scope, domain.RecordEvent, e.Kind, e.Payload)
	default:
		e.Payload, err = k.openPlain(ctx, scope, classBody, e.Payload)
		if err != nil {
			err = fmt.Errorf("ledger entry %q: %w", e.Entry, err)
		}
	}
	return e, err
}

func (k codec) openEntries(ctx context.Context, es []domain.LedgerEntry) ([]domain.LedgerEntry, error) {
	for i := range es {
		e, err := k.openEntry(ctx, es[i])
		if err != nil {
			return nil, err
		}
		es[i] = e
	}
	return es, nil
}

func (k codec) openOutside(ctx context.Context, es []domain.OutsideEntry) ([]domain.OutsideEntry, error) {
	for i, e := range es {
		if len(e.Payload) == 0 {
			continue
		}
		scope, err := readScope(e.Content, "outside entry")
		if err != nil {
			return nil, err
		}
		rec := domain.RecordOutbox
		switch e.Entry {
		case domain.OutsidePosted:
			rec = domain.RecordMessage
		case domain.OutsideFact:
			rec = domain.RecordEvent
		}
		if es[i].Payload, err = k.openPayload(ctx, scope, rec, e.Kind, e.Payload); err != nil {
			return nil, err
		}
	}
	return es, nil
}

func (k codec) openStream(ctx context.Context, es []domain.StreamEntry) ([]domain.StreamEntry, error) {
	for i, e := range es {
		if len(e.Payload) == 0 {
			continue
		}
		scope, err := readScope(e.Content, "stream entry")
		if err != nil {
			return nil, err
		}
		if es[i].Payload, err = k.openPayload(ctx, scope, domain.RecordOutbox, e.Kind, e.Payload); err != nil {
			return nil, err
		}
	}
	return es, nil
}

func (k codec) openActorEntries(ctx context.Context, es []domain.ActorEntry) ([]domain.ActorEntry, error) {
	for i, e := range es {
		if e.Recorded != nil {
			st, err := k.openStep(ctx, *e.Recorded)
			if err != nil {
				return nil, err
			}
			es[i].Recorded = &st
		}
		if len(e.Body) == 0 {
			continue
		}
		scope, err := readScope(e.Content, "actor ledger row")
		if err != nil {
			return nil, err
		}
		switch e.Entry {
		case "message", "processed", "withdrawn":
			if e.Type == string(domain.KindUndeliverable) {
				es[i].Body, err = k.openUndeliverable(ctx, scope, e.Body)
			} else {
				es[i].Body, err = k.openPayload(ctx, scope, domain.RecordMessage, e.Type, e.Body)
			}
		case "outbox":
			es[i].Body, err = k.openPayload(ctx, scope, domain.RecordOutbox, e.Type, e.Body)
		case "event":
			es[i].Body, err = k.openPayload(ctx, scope, domain.RecordEvent, e.Type, e.Body)
		default:
			es[i].Body, err = k.openPlain(ctx, scope, classBody, e.Body)
		}
		if err != nil {
			return nil, err
		}
	}
	return es, nil
}
