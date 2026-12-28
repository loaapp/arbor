package kernel

import (
	"context"
	"encoding/json"
	"time"

	"github.com/loaapp/arbor/domain"
)

// A fork or an import of sealed content (docs/2026-12-26-design-content-
// encryption.md §8, D3). A fork mints new actor and binding ids and renames
// every one of the origin's inside the values it copies; a sealed value is
// opaque to the store, so the codec, which holds the plaintext, renames them
// in Go at the fork. It reads the origin's rows up to the fork point
// (opened), plans the fork over them exactly as the store does (PlanFork:
// one rule), finds the values the rename changed, seals each anew under the
// scope the fork keeps and hands the store the sealed forms with the
// command (ForkRewrites). A value the rename leaves alone is copied as it
// is, its blob shared with the origin's. The store renames what it can read,
// the clear head of a value, as it does a clear row's; the sealed rest is the
// codec's, never both by one party.

// scratch is a position counter for a plan nothing is written from.
func scratch() func() int64 {
	n := int64(0)
	return func() int64 { n++; return n }
}

// fork is ForkSession on a sealing node.
func (s *Store) fork(ctx context.Context, cmd domain.ForkCmd, now time.Time) (domain.Session, error) {
	// what the store refuses of a command on its own (its shape, an origin
	// that is not there) it refuses first, in its words: nothing is read or
	// sealed for a fork that will not be made
	if err := cmd.Validate(); err != nil {
		return s.CoordinationStore.ForkSession(ctx, cmd, now)
	}
	origin, err := s.CoordinationStore.GetSession(ctx, cmd.From)
	if err != nil {
		return s.CoordinationStore.ForkSession(ctx, cmd, now)
	}
	scope, err := scopeOf(cmd.Content, "a fork")
	if err != nil {
		return domain.Session{}, err
	}
	if origin, err = s.k.openSession(ctx, origin); err != nil {
		return domain.Session{}, err
	}
	// what the store refuses first, refused first: a scope that is not the
	// origin's is read under no key of ours
	if err := domain.CheckContentScope(origin, "", cmd.Content); err != nil {
		return domain.Session{}, err
	}
	if origin.Status == domain.SessionArchived {
		return s.CoordinationStore.ForkSession(ctx, cmd, now)
	}
	src, err := s.forkSource(ctx, origin, cmd.At)
	if err != nil {
		return domain.Session{}, err
	}
	plan, err := domain.PlanFork(src, cmd, now, scratch())
	if err != nil {
		return domain.Session{}, err
	}
	rw, err := s.k.sealChanges(ctx, scope, plan.Changes(src, cmd.AgentIDs))
	if err != nil {
		return domain.Session{}, err
	}
	if err := s.k.sealForkCmd(ctx, scope, &cmd); err != nil {
		return domain.Session{}, err
	}
	cmd.Rewrites = rw
	ses, err := s.CoordinationStore.ForkSession(ctx, cmd, now)
	if err != nil {
		return ses, err
	}
	return s.k.openSession(ctx, ses)
}

// forkPage is how many ledger rows the origin is read in at once.
const forkPage = 500

// forkSource is the origin as a fork reads it, up to the fork point at, from
// the opened reads of the store: the actors, the bindings and the ledger as
// an archive of the origin would hold them.
func (s *Store) forkSource(ctx context.Context, origin domain.Session, at int64) (domain.ForkSource, error) {
	agents, err := s.ListAgents(ctx, origin.ID)
	if err != nil {
		return domain.ForkSource{}, err
	}
	binds, err := s.CoordinationStore.ListBindings(ctx, origin.ID)
	if err != nil {
		return domain.ForkSource{}, err
	}
	var entries []domain.LedgerEntry
	var after int64
read:
	for {
		rows, err := s.LedgerSince(ctx, origin.ID, after, forkPage)
		if err != nil {
			return domain.ForkSource{}, err
		}
		for _, e := range rows {
			if e.Pos > at {
				break read
			}
			entries = append(entries, e)
		}
		if len(rows) < forkPage {
			break
		}
		after = rows[len(rows)-1].Pos
	}
	return domain.ForkSourceOf(domain.Archive{Session: origin, Head: at, Actors: agents, Bindings: binds, Entries: entries}), nil
}

// sealChanges seals what a fork or an import's rename changed (domain.
// ForkChanges, plaintext) into the forms a store writes (domain.ForkRewrites).
// An actor's state and projections are always sealed anew; a message, event,
// step or outbox row only when the rename changed it.
func (k codec) sealChanges(ctx context.Context, scope domain.ScopeKey, ch domain.ForkChanges) (*domain.ForkRewrites, error) {
	rw := &domain.ForkRewrites{}
	var err error
	for id, a := range ch.Agents {
		var r domain.AgentRewrite
		if r.State, err = k.enc(ctx, scope, classState, a.State); err != nil {
			return nil, err
		}
		if r.Projection, err = k.enc(ctx, scope, classProjection, a.Projection); err != nil {
			return nil, err
		}
		if r.InitialProjection, err = k.enc(ctx, scope, classProjection, a.InitialProjection); err != nil {
			return nil, err
		}
		if rw.Agents == nil {
			rw.Agents = map[string]domain.AgentRewrite{}
		}
		rw.Agents[id] = r
	}
	for pos, m := range ch.Messages {
		var v json.RawMessage
		if m.Kind == string(domain.KindUndeliverable) {
			if v, err = k.sealBounce(ctx, scope, m.Payload); err != nil {
				return nil, err
			}
		} else if domain.PayloadPolicy(domain.RecordMessage, m.Kind).Clear {
			continue // the store renames what it stores in clear
		} else if v, err = k.encRaw(ctx, scope, m.Payload); err != nil {
			return nil, err
		}
		if rw.Messages == nil {
			rw.Messages = map[int64]json.RawMessage{}
		}
		rw.Messages[pos] = v
	}
	for pos, e := range ch.Events {
		if domain.PayloadPolicy(domain.RecordEvent, e.Kind).Clear {
			continue
		}
		v, err := k.encRaw(ctx, scope, e.Payload)
		if err != nil {
			return nil, err
		}
		if rw.Events == nil {
			rw.Events = map[int64]json.RawMessage{}
		}
		rw.Events[pos] = v
	}
	for pos, e := range ch.Outbox {
		stored, digest, err := k.sealPayload(ctx, scope, domain.RecordOutbox, e.Kind, e.Payload)
		if err != nil {
			return nil, err
		}
		if rw.Outbox == nil {
			rw.Outbox = map[int64]domain.BlobRewrite{}
		}
		rw.Outbox[pos] = domain.BlobRewrite{Payload: stored, Digest: digest}
	}
	for pos, st := range ch.Steps {
		var r domain.StepRewrite
		if len(st.Entries) > 0 {
			if r.Entries, err = k.c.Seal(ctx, scope, classBody, st.Entries); err != nil {
				return nil, err
			}
			if r.EntriesDigest, err = k.c.Digest(ctx, scope, st.Entries); err != nil {
				return nil, err
			}
		}
		if st.HasNotes {
			if r.Notes, err = k.sealNotes(ctx, scope, st.Notes); err != nil {
				return nil, err
			}
			if r.Notes == nil {
				r.Notes = []domain.Note{}
			}
		}
		if r.Projection, err = k.enc(ctx, scope, classProjection, st.Projection); err != nil {
			return nil, err
		}
		if rw.Steps == nil {
			rw.Steps = map[int64]domain.StepRewrite{}
		}
		rw.Steps[pos] = r
	}
	return rw, nil
}

// enc is raw sealed as one text, "" for none.
func (k codec) enc(ctx context.Context, scope domain.ScopeKey, class string, raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	return k.c.Seal(ctx, scope, class, raw)
}

// encRaw is a payload's sealed whole as the JSON string a rewrite holds.
func (k codec) encRaw(ctx context.Context, scope domain.ScopeKey, raw json.RawMessage) (json.RawMessage, error) {
	text, err := k.c.Seal(ctx, scope, classBody, raw)
	if err != nil {
		return nil, err
	}
	return marshalString(text), nil
}

// sealBounce is a bounce (undeliverable) as it is stored, whole: its own
// members clear and the payload of the message that bounced sealed as that
// message's was (openUndeliverable's inverse).
func (k codec) sealBounce(ctx context.Context, scope domain.ScopeKey, plain json.RawMessage) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(plain, &obj) != nil {
		return nil, domain.Internal("a bounce is not an object", nil)
	}
	inner, ok := obj["payload"]
	if !ok || len(inner) == 0 {
		return plain, nil
	}
	var kind string
	_ = json.Unmarshal(obj["kind"], &kind)
	sealed, _, err := k.sealPayload(ctx, scope, domain.RecordMessage, kind, inner)
	if err != nil {
		return nil, err
	}
	obj["payload"] = sealed
	return json.Marshal(obj)
}
