package domain

import (
	"bytes"
	"encoding/json"
)

// A fork or an import of a session whose content is sealed
// (docs/2026-12-26-design-content-encryption.md §8, wave C4) renames the
// origin's ids inside values a store cannot read. The codec over the store
// (content/kernel) holds the plaintext, so it runs the rule itself, once, at
// the fork: it plans the fork over the opened rows (PlanFork), finds the
// values the rename changed (ForkPlan.Changes), seals each anew under the
// scope the fork keeps and hands the store the sealed forms (ForkRewrites).
// The store writes them where it would have written the origin's value
// re-keyed, and rewrites nothing inside a sealed value itself: the members
// of a clear head are the store's to rename (as a clear row's are), the
// sealed rest the codec's, never both by one party.
//
// A command that carries Rewrites (non-nil, even when empty) is a sealed
// one: the fork keeps no rekey-on-read (ForkPlan.Rekey is zero), since
// everything a read opens was renamed when it was written.

// EncMember is the member that holds the sealed whole of a payload whose
// head stays clear beside it.
const EncMember = "$enc"

// ForkRewrites are the sealed values a fork or an import writes in place of
// its origin's, by what names the origin's row: an actor by its id, a
// message by its seq, a step, an outbox row and an event by their position.
// A value the rename leaves alone has no entry, and its row is copied as it
// is (a step's entries and an outbox row's payload stay the origin's blob,
// shared, which is what keeps a fork cheap for the values that name no actor).
type ForkRewrites struct {
	Agents   map[string]AgentRewrite   `json:"agents,omitempty"`
	Messages map[int64]json.RawMessage `json:"messages,omitempty"`
	Steps    map[int64]StepRewrite     `json:"steps,omitempty"`
	Outbox   map[int64]BlobRewrite     `json:"outbox,omitempty"`
	Events   map[int64]json.RawMessage `json:"events,omitempty"`
}

// AgentRewrite is an actor's sealed state and projections. Each is a sealed
// text (domain.IsSealed) that goes where the origin's sealed whole was
// (WithEnc); "" leaves the value as the store copies it.
type AgentRewrite struct {
	State             string `json:"state,omitempty"`
	Projection        string `json:"projection,omitempty"`
	InitialProjection string `json:"initial_projection,omitempty"`
}

// StepRewrite is a step's sealed values: its entries (a sealed text and its
// keyed digest, written as the fork's own blob), its notes whole (each
// sealed as its type says) and its projection (a sealed text, as an
// actor's).
type StepRewrite struct {
	Entries       string `json:"entries,omitempty"`
	EntriesDigest string `json:"entries_digest,omitempty"`
	Notes         []Note `json:"notes,omitempty"`
	Projection    string `json:"projection,omitempty"`
}

// BlobRewrite is an outbox row's payload as it is stored (its clear head
// beside the sealed whole, or a sealed string) and the keyed digest that
// names its blob.
type BlobRewrite struct {
	Payload json.RawMessage `json:"payload"`
	Digest  string          `json:"digest,omitempty"`
}

// A message's or an event's entry is a JSON string, a sealed text that goes
// where the origin's sealed whole was (WithEnc), or a JSON object, the whole
// stored form (a bounce, whose nested payload is sealed on its own). Use
// MergeRewrite to read one.

// WithEnc is stored with its sealed whole replaced by enc: the "$enc" member
// of an object (the clear head stays as the store has it), or the string a
// payload sealed whole is. A value that is neither (null, a clear payload)
// is returned as it is.
func WithEnc(stored json.RawMessage, enc string) json.RawMessage {
	if enc == "" {
		return stored
	}
	t := bytes.TrimSpace(stored)
	if len(t) == 0 {
		return stored
	}
	switch t[0] {
	case '"':
		b, _ := json.Marshal(enc)
		return b
	case '{':
		var obj map[string]json.RawMessage
		if json.Unmarshal(t, &obj) != nil {
			return stored
		}
		b, _ := json.Marshal(enc)
		obj[EncMember] = b
		out, err := json.Marshal(obj)
		if err != nil {
			return stored
		}
		return out
	}
	return stored
}

// MergeRewrite is stored with a message's or an event's rewrite applied: a
// whole stored form replaces it, a sealed text goes where its sealed whole
// was.
func MergeRewrite(stored, rewrite json.RawMessage) json.RawMessage {
	t := bytes.TrimSpace(rewrite)
	if len(t) == 0 {
		return stored
	}
	if t[0] == '{' {
		return rewrite
	}
	var enc string
	if t[0] == '"' && json.Unmarshal(t, &enc) == nil {
		return WithEnc(stored, enc)
	}
	return stored
}

// ForkChanges are the values a planned fork or import changed from the
// origin's, in plaintext, by the same keys as ForkRewrites: what the codec
// seals. An actor's state and projections are always listed (its row is
// written anew whatever it holds); a message, step, outbox row or event only
// when the rename changed it.
type ForkChanges struct {
	Agents   map[string]AgentChange
	Messages map[int64]PayloadChange
	Steps    map[int64]StepChange
	Outbox   map[int64]PayloadChange
	Events   map[int64]PayloadChange
}

// AgentChange is an actor's values as the fork writes them.
type AgentChange struct {
	State, Projection, InitialProjection json.RawMessage
}

// PayloadChange is a row's payload as the fork writes it, and its kind
// (which says how the payload is stored).
type PayloadChange struct {
	Kind    string
	Payload json.RawMessage
}

// StepChange is a step's values as the fork writes them; a nil field is one
// the rename left alone.
type StepChange struct {
	Entries    json.RawMessage
	Notes      []Note
	HasNotes   bool
	Projection json.RawMessage
}

// Changes reads, from a plan made over src, what the rename changed. agentIDs
// is the command's origin id to fork id map. The plan must come from
// PlanFork or PlanImportRows (it needs the origin positions, which PlanImport
// drops).
func (p ForkPlan) Changes(src ForkSource, agentIDs map[string]string) ForkChanges {
	out := ForkChanges{
		Agents:   map[string]AgentChange{},
		Messages: map[int64]PayloadChange{},
		Steps:    map[int64]StepChange{},
		Outbox:   map[int64]PayloadChange{},
		Events:   map[int64]PayloadChange{},
	}
	origin := map[string]string{}
	copied := map[string]bool{}
	for _, a := range p.Agents {
		copied[a.ID] = true
	}
	for old, n := range agentIDs {
		if copied[n] {
			origin[n] = old
		}
	}
	for _, a := range p.Agents {
		out.Agents[origin[a.ID]] = AgentChange{State: a.State, Projection: a.Projection, InitialProjection: a.InitialProjection}
	}
	msgs := map[int64]Message{}
	for _, m := range src.Messages {
		msgs[m.Seq] = m
	}
	for _, m := range p.Messages {
		o := p.OriginPos[m.Seq]
		if bytes.Equal(msgs[o].Payload, m.Payload) {
			continue
		}
		out.Messages[o] = PayloadChange{Kind: string(m.Kind), Payload: m.Payload}
	}
	steps := map[int64]TurnStep{}
	for _, st := range src.Steps {
		steps[st.Pos] = st
	}
	for _, st := range p.Steps {
		o := p.OriginPos[st.Pos]
		was := steps[o]
		var c StepChange
		changed := false
		if !bytes.Equal(was.Entries, st.Entries) {
			c.Entries, changed = st.Entries, true
		}
		if !equalNotes(was.Notes, st.Notes) {
			c.Notes, c.HasNotes, changed = st.Notes, true, true
		}
		if !bytes.Equal(was.Projection, st.Projection) {
			c.Projection, changed = st.Projection, true
		}
		if changed {
			out.Steps[o] = c
		}
	}
	box := map[int64]OutboxEvent{}
	for _, e := range src.Outbox {
		box[e.Pos] = e
	}
	for _, e := range p.Outbox {
		o := p.OriginPos[e.Pos]
		if !bytes.Equal(box[o].Payload, e.Payload) {
			out.Outbox[o] = PayloadChange{Kind: e.Kind, Payload: e.Payload}
		}
	}
	evs := map[int64]ForkEventRow{}
	for _, e := range src.Events {
		evs[e.Pos] = e
	}
	for _, e := range p.Events {
		o, ok := p.OriginPos[e.Pos]
		if !ok { // the forked event, the fork's own
			continue
		}
		if !bytes.Equal(evs[o].Payload, e.Payload) {
			out.Events[o] = PayloadChange{Kind: e.Kind, Payload: e.Payload}
		}
	}
	return out
}

func equalNotes(was, now []Note) bool {
	a, _ := json.Marshal(was)
	b, _ := json.Marshal(now)
	return bytes.Equal(a, b)
}

// applyRewrites puts a sealed command's rewrites into the plan: each value
// the codec sealed anew replaces the one the plan made of the origin's
// stored form (whose clear head the plan renamed). The step entries and
// outbox payloads that are replaced are the fork's own bytes
// (ForkPlan.OwnBlob), not the origin's shared.
func (p *ForkPlan) applyRewrites(rw *ForkRewrites) {
	if rw == nil {
		return
	}
	p.Rekey = ForkRekey{}
	p.OwnBlob = map[int64]bool{}
	origin := p.originAgent
	for i := range p.Agents {
		a := &p.Agents[i]
		r, ok := rw.Agents[origin[a.ID]]
		if !ok {
			continue
		}
		a.State = WithEnc(a.State, r.State)
		a.Projection = WithEnc(a.Projection, r.Projection)
		a.InitialProjection = WithEnc(a.InitialProjection, r.InitialProjection)
	}
	for i := range p.Messages {
		if r, ok := rw.Messages[p.OriginPos[p.Messages[i].Seq]]; ok {
			p.Messages[i].Payload = MergeRewrite(p.Messages[i].Payload, r)
		}
	}
	for i := range p.Steps {
		st := &p.Steps[i]
		r, ok := rw.Steps[p.OriginPos[st.Pos]]
		if !ok {
			continue
		}
		if r.Entries != "" {
			b, _ := json.Marshal(r.Entries)
			st.Entries, st.EntriesDigest = b, r.EntriesDigest
			p.OwnBlob[st.Pos] = true
		}
		if r.Notes != nil {
			st.Notes = r.Notes
		}
		st.Projection = WithEnc(st.Projection, r.Projection)
	}
	for i := range p.Outbox {
		e := &p.Outbox[i]
		if r, ok := rw.Outbox[p.OriginPos[e.Pos]]; ok {
			e.Payload, e.PayloadDigest = r.Payload, r.Digest
			p.OwnBlob[e.Pos] = true
		}
	}
	for i := range p.Events {
		if o, ok := p.OriginPos[p.Events[i].Pos]; ok {
			if r, ok := rw.Events[o]; ok {
				p.Events[i].Payload = MergeRewrite(p.Events[i].Payload, r)
			}
		}
	}
}
