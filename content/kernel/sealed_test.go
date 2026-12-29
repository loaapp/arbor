package kernel_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/content/kernel"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/store/memory"
)

var (
	t0    = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	owner = domain.ContentOwner{App: "care", Partition: "ashfall"}
)

// planted are strings that must not appear in any row of the store beneath
// the codec, whatever the row.
var planted = []string{"PLANT-body", "PLANT-state", "PLANT-summary", "PLANT-record", "PLANT-note", "PLANT-send", "PLANT-name", "PLANT-params", "PLANT-event"}

type rig struct {
	inner  *memory.CoordinationStore
	fake   *ciphertest.Fake
	cipher *cipher.Cipher
	store  domain.CoordinationStore
	ses    domain.Session
	root   domain.Agent
}

func newRig(t *testing.T) *rig {
	t.Helper()
	clock := ciphertest.NewClock(t0)
	fake := ciphertest.NewFake(clock)
	c := cipher.New(fake, clock)
	inner := memory.NewCoordinationStore()
	r := &rig{inner: inner, fake: fake, cipher: c, store: kernel.Seal(inner, c)}
	root := domain.Agent{ID: "care.root", SessionID: "care.s1", DefinitionURN: "care:root:1", Status: domain.AgentInitializing,
		State: json.RawMessage(`{"secret":"PLANT-state"}`), MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0, Content: owner}
	ses := domain.Session{ID: "care.s1", Status: domain.SessionRunning, EntryAgent: root.ID, CreatedAt: t0,
		Definition: domain.Definition{App: "care", Partition: "ashfall", Release: "1.0.0", Build: "d1",
			Manifest: json.RawMessage(`{"app":"care","roots":["root"],"agents":{"root":{"modules":{}}}}`), Params: json.RawMessage(`{"q":"PLANT-params"}`)}}
	boot := domain.Message{ID: "boot", SessionID: ses.ID, ToAgent: root.ID, Kind: domain.KindBoot, Payload: json.RawMessage(`{"text":"PLANT-body"}`),
		DeliverAt: t0, CreatedAt: t0, Content: owner}
	require.NoError(t, r.store.CreateSession(context.Background(), ses, []domain.Agent{root}, []domain.Message{boot}, nil))
	r.ses, r.root = ses, root
	return r
}

// commit runs one step of the root that records, notes, shows, sends and
// ends, all carrying planted text.
func (r *rig) commit(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := r.store.ClaimAgent(ctx, r.root.ID, "node-a", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, r.store.CommitStep(ctx, domain.StepCommit{
		SessionID: r.ses.ID, Content: owner, AgentID: r.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[{"type":"message","text":"PLANT-record"}]`),
			Notes:      []domain.Note{{Type: "loop.note", Body: json.RawMessage(`{"why":"PLANT-note"}`)}},
			State:      json.RawMessage(`{"secret":"PLANT-state","n":1}`),
			Projection: json.RawMessage(`{"status":{"text":"working"},"summary":"PLANT-summary","held":[{"call_id":"c1","tool":"ask"}]}`),
			Status:     domain.AgentRunning, Consumed: seqsOf(c.Due),
			Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: json.RawMessage(`{"text":"PLANT-send"}`)}}}}, t0))
	require.NoError(t, r.store.ReleaseLease(ctx, r.root.ID, c.Agent.Epoch))
	require.NoError(t, r.store.AppendEvents(ctx, r.ses.ID, []domain.LedgerEvent{{AgentID: r.root.ID,
		Kind: "guardrail_warn", Payload: json.RawMessage(`{"agent_id":"care.root","text":"PLANT-event"}`), Content: owner}}, t0))
	_, err = r.store.JoinParticipant(ctx, r.ses.ID, domain.Participant{Role: "staff", Subject: "s-1", Audience: "employee", Name: "PLANT-name", JoinedAt: t0, Content: owner}, 0)
	require.NoError(t, err)
}

func seqsOf(ms []domain.Message) []int64 {
	var out []int64
	for _, m := range ms {
		out = append(out, m.Seq)
	}
	return out
}

// dump is every row the inner store holds of the session, as the stores
// return them, as JSON text (the fields a row marshals, and those it marks
// json:"-" by name).
func (r *rig) dump(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	var b strings.Builder
	add := func(v any, err error) {
		require.NoError(t, err)
		j, err := json.Marshal(v)
		require.NoError(t, err)
		b.Write(j)
		b.WriteByte('\n')
	}
	s, err := r.inner.GetSession(ctx, r.ses.ID)
	add(s, err)
	add(r.inner.LedgerSince(ctx, r.ses.ID, 0, 0))
	add(r.inner.ListAgents(ctx, r.ses.ID))
	add(r.inner.LoadSteps(ctx, r.root.ID, 1))
	add(r.inner.ActorLedger(ctx, r.ses.ID, r.root.ID, 0, 0, false))
	add(r.inner.SessionSnapshot(ctx, domain.SnapshotQuery{SessionIDs: []string{r.ses.ID}, Ledger: true, Steps: true}))
	// the agents' state and the steps' entries are json.RawMessage fields the
	// marshalling above carries; the strings must not appear in any of them
	return b.String()
}

// TestARawReadShowsNoPlaintextOfTheContentFields: what the store beneath the
// codec holds of a session's bodies, results, states, projections, notes,
// sends, names, params and events is sealed: none of the planted strings is
// in it, while the codec reads every one back.
func TestARawReadShowsNoPlaintextOfTheContentFields(t *testing.T) {
	r := newRig(t)
	r.commit(t)
	raw := r.dump(t)
	for _, p := range planted {
		assert.NotContains(t, raw, p, "the store holds %s in clear", p)
	}
	// and the codec opens what it sealed
	ctx := context.Background()
	a, err := r.store.GetAgent(ctx, r.root.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"secret":"PLANT-state","n":1}`, string(a.State))
	assert.Contains(t, string(a.Projection), "PLANT-summary")
	steps, err := r.store.LoadSteps(ctx, r.root.ID, 1)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	assert.Contains(t, string(steps[0].Entries), "PLANT-record")
	assert.Contains(t, string(steps[0].Notes[0].Body), "PLANT-note")
	ses, err := r.store.GetSession(ctx, r.ses.ID)
	require.NoError(t, err)
	assert.Contains(t, string(ses.Definition.Params), "PLANT-params")
	assert.Equal(t, "PLANT-name", ses.Participants[len(ses.Participants)-1].Name)
	rows, err := r.store.LedgerSince(ctx, r.ses.ID, 0, 0)
	require.NoError(t, err)
	var seen []string
	for _, e := range rows {
		seen = append(seen, string(e.Payload))
	}
	joined := strings.Join(seen, "\n")
	for _, p := range []string{"PLANT-body", "PLANT-send", "PLANT-event"} {
		assert.Contains(t, joined, p, "the ledger reads %s back", p)
	}
}

// TestThePlainWrapSealsNothing: the identity codec is the clear node's, and
// the same dump shows the planted text (the test above proves something).
func TestThePlainWrapSealsNothing(t *testing.T) {
	r := newRig(t)
	r.store = kernel.Wrap(r.inner)
	r.commit(t)
	raw := r.dump(t)
	assert.Contains(t, raw, "PLANT-record")
}

// TestAWriteThatStatesNoScopeIsRefused: a sealing node refuses content it
// cannot place under a key, whatever the write.
func TestAWriteThatStatesNoScopeIsRefused(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	zero := domain.ContentOwner{}
	c, ok, err := r.store.ClaimAgent(ctx, r.root.ID, "node-a", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	refused := func(what string, err error) {
		t.Helper()
		assert.True(t, domain.HasCode(err, domain.CodeContentScopeMismatch), "%s: %v", what, err)
	}
	refused("a commit", r.store.CommitStep(ctx, domain.StepCommit{SessionID: r.ses.ID, Content: zero, AgentID: r.root.ID, Epoch: c.Agent.Epoch, Step: 1,
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: seqsOf(c.Due), State: json.RawMessage(`{"a":1}`)}}, t0))
	_, _, err = r.store.InsertMessage(ctx, domain.Message{ID: "m2", SessionID: r.ses.ID, ToAgent: r.root.ID, Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"x"}`), DeliverAt: t0, CreatedAt: t0}, t0)
	refused("a message", err)
	refused("events", r.store.AppendEvents(ctx, r.ses.ID, []domain.LedgerEvent{{AgentID: r.root.ID, Kind: "guardrail_warn", Payload: json.RawMessage(`{"text":"x"}`)}}, t0))
	_, err = r.store.JoinParticipant(ctx, r.ses.ID, domain.Participant{Role: "staff", Subject: "s", Audience: "employee", Name: "n", JoinedAt: t0}, 0)
	refused("a participant", err)
	// an import is refused first by the C4 guard, whatever it states
	// the refused writes left nothing: the step the claim holds is still uncommitted
	steps, err := r.store.LoadSteps(ctx, r.root.ID, c.Agent.Epoch)
	require.NoError(t, err)
	assert.Empty(t, steps)
}

// TestAValueOfAnotherScopeIsRefused: a sealed value moved into a row of
// another scope (a row copied between partitions by a bug or an attacker with
// the database) does not open: the scope is bound as associated data.
func TestAValueOfAnotherScopeIsRefused(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	other := domain.ContentOwner{App: "care", Partition: "elsewhere"}
	foreign, err := r.cipher.Seal(ctx, other.Scope(), "kernel.state", []byte(`{"stolen":true}`))
	require.NoError(t, err)
	// plant it, as a JSON string, in the root's state row beneath the codec
	c, ok, err := r.inner.ClaimAgent(ctx, r.root.ID, "node-a", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, r.inner.CommitStep(ctx, domain.StepCommit{SessionID: r.ses.ID, Content: owner, AgentID: r.root.ID, Epoch: c.Agent.Epoch, Step: 1,
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: seqsOf(c.Due), State: json.RawMessage(`"` + foreign + `"`)}}, t0))
	_, err = r.store.GetAgent(ctx, r.root.ID)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeContentScope), "a value of another scope: %v", err)
}

// TestADestroyedKeyMakesReadsFail: destroying the scope's key is erasure: what
// was sealed under it no longer opens, and says why.
func TestADestroyedKeyMakesReadsFail(t *testing.T) {
	r := newRig(t)
	r.commit(t)
	ctx := context.Background()
	_, err := r.store.GetAgent(ctx, r.root.ID)
	require.NoError(t, err)
	require.NoError(t, r.cipher.Destroy(ctx, owner.Scope()))
	for what, err := range map[string]error{
		"an agent": func() error { _, err := r.store.GetAgent(ctx, r.root.ID); return err }(),
		"steps":    func() error { _, err := r.store.LoadSteps(ctx, r.root.ID, 1); return err }(),
		"ledger":   func() error { _, err := r.store.LedgerSince(ctx, r.ses.ID, 0, 0); return err }(),
		"session":  func() error { _, err := r.store.GetSession(ctx, r.ses.ID); return err }(),
	} {
		assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "%s: %v", what, err)
	}
}

// TestRekeyLeavesASealedValueAlone: a fork's rekey-on-read (domain.RekeyJSON)
// rewrites ids it finds in a document; a sealed text has no id in it to find,
// so it comes through byte for byte. The rewrite of what a sealed value holds
// is the codec's, once it has opened it (wave C4).
func TestRekeyLeavesASealedValueAlone(t *testing.T) {
	r := newRig(t)
	sealed, err := r.cipher.Seal(context.Background(), owner.Scope(), "kernel.body", []byte(`{"to":"care.one-1"}`))
	require.NoError(t, err)
	for _, doc := range []string{`"` + sealed + `"`, `{"agent_id":"care.one-1","$enc":"` + sealed + `"}`} {
		got := domain.RekeyJSON(json.RawMessage(doc), map[string]string{"care.one-1": "care.fk-one-1"})
		var in, out map[string]any
		if strings.HasPrefix(doc, "{") {
			require.NoError(t, json.Unmarshal([]byte(doc), &in))
			require.NoError(t, json.Unmarshal(got, &out))
			assert.Equal(t, sealed, out["$enc"], "the sealed text is untouched")
			assert.Equal(t, "care.fk-one-1", out["agent_id"], "the head, in clear, is rewritten")
		} else {
			assert.Equal(t, doc, string(got))
		}
	}
}

// A writer of the database may put plaintext where sealed content belongs,
// under any kind it likes: a kind that happens to be control elsewhere (a
// clear column names it) is not a licence. Only the values a store
// procedure writes itself are read unsealed (§3.1).
func TestAPlaintextBodyUnderAControlKindIsRefused(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"reply", "heard", "outcome", "child_event", "guardrail_warn", "undeliverable", "terminate"} {
		t.Run(kind, func(t *testing.T) {
			r := newRig(t)
			_, _, err := r.inner.InsertMessage(ctx, domain.Message{ID: "plant-" + kind, SessionID: r.ses.ID, ToAgent: r.root.ID,
				Kind: domain.MessageKind(kind), Payload: json.RawMessage(`{"text":"PLANT-body"}`), DeliverAt: t0, CreatedAt: t0, Content: owner}, t0)
			require.NoError(t, err)
			_, _, err = r.inner.InsertMessage(ctx, domain.Message{ID: "plant2-" + kind, SessionID: r.ses.ID, ToAgent: r.root.ID,
				Kind: domain.MessageKind(kind), Payload: json.RawMessage(`"PLANT-body"`), DeliverAt: t0, CreatedAt: t0, Content: owner}, t0)
			require.NoError(t, err)
			m, ok, err := r.store.MessageByID(ctx, r.ses.ID, "plant-"+kind)
			require.Error(t, err, "%+v %v", m, ok)
			assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
		})
	}
}

// What a procedure writes in clear stays readable: a terminate's reason, a
// child's close, a null body.
func TestWhatAProcedureWritesInClearIsStillRead(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	for id, m := range map[string]domain.Message{
		"term":  {Kind: domain.KindTerminate, Payload: json.RawMessage(`{"reason":"done"}`)},
		"child": {Kind: domain.KindChildEvent, Payload: json.RawMessage(`{"child":"c","event":"closed","status":"closed"}`)},
		"null":  {Kind: "reply", Payload: json.RawMessage(`null`)},
	} {
		m.ID, m.SessionID, m.ToAgent, m.DeliverAt, m.CreatedAt, m.Content = id, r.ses.ID, r.root.ID, t0, t0, owner
		_, _, err := r.inner.InsertMessage(ctx, m, t0)
		require.NoError(t, err)
		got, ok, err := r.store.MessageByID(ctx, r.ses.ID, id)
		require.NoError(t, err, id)
		require.True(t, ok)
		assert.JSONEq(t, string(m.Payload), string(got.Payload), id)
	}
}

// commitNaming is commit with the root's own id inside every sealed value a
// fork renames: the state, the recorded entries, the notes, a send, an event.
func (r *rig) commitNaming(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := r.store.ClaimAgent(ctx, r.root.ID, "node-a", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, r.store.CommitStep(ctx, domain.StepCommit{
		SessionID: r.ses.ID, Content: owner, AgentID: r.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[{"type":"message","text":"PLANT-record care.root"}]`),
			Notes:      []domain.Note{{Type: "loop.note", Body: json.RawMessage(`{"why":"PLANT-note care.root"}`)}},
			State:      json.RawMessage(`{"secret":"PLANT-state","owner":"care.root"}`),
			Projection: json.RawMessage(`{"status":{"text":"working"},"summary":"PLANT-summary care.root","held":[{"call_id":"c1","tool":"ask"}]}`),
			Status:     domain.AgentRunning, Consumed: seqsOf(c.Due),
			Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: json.RawMessage(`{"text":"PLANT-send care.root"}`)}}}}, t0))
	require.NoError(t, r.store.ReleaseLease(ctx, r.root.ID, c.Agent.Epoch))
	require.NoError(t, r.store.AppendEvents(ctx, r.ses.ID, []domain.LedgerEvent{{AgentID: r.root.ID,
		Kind: "guardrail_warn", Payload: json.RawMessage(`{"agent_id":"care.root","text":"PLANT-event care.root"}`), Content: owner}}, t0))
}

// head is the session's last write end.
func (r *rig) head(t *testing.T) int64 {
	t.Helper()
	rows, err := r.store.LedgerSince(context.Background(), r.ses.ID, 0, 0)
	require.NoError(t, err)
	var at int64
	for _, e := range rows {
		if e.ForkPoint {
			at = e.Pos
		}
	}
	require.NotZero(t, at)
	return at
}

// A sealing node forks: every sealed value of the fork names the fork's
// actors (the rename of ids is the codec's, in plaintext), the origin's rows
// are as they were, and the store beneath holds none of the planted text.
func TestAForkOfSealedContentNamesTheForksIds(t *testing.T) {
	r := newRig(t)
	r.commitNaming(t)
	ctx := context.Background()
	at := r.head(t)
	fork, err := r.store.ForkSession(ctx, domain.ForkCmd{Content: owner, From: r.ses.ID, At: at, NewID: "care.f1",
		AgentIDs: map[string]string{r.root.ID: "care.f1root"}, By: "op"}, t0)
	require.NoError(t, err)
	assert.Equal(t, "care.f1", fork.ID)

	a, err := r.store.GetAgent(ctx, "care.f1root")
	require.NoError(t, err)
	assert.Contains(t, string(a.State), `"owner":"care.f1root"`)
	assert.NotContains(t, string(a.State), "care.root")
	assert.Contains(t, string(a.Projection), "PLANT-summary care.f1root")
	steps, err := r.store.LoadSteps(ctx, "care.f1root", 1)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	assert.Contains(t, string(steps[0].Entries), "PLANT-record care.f1root")
	assert.NotContains(t, string(steps[0].Entries), "care.root")
	assert.Contains(t, string(steps[0].Notes[0].Body), "PLANT-note care.f1root")
	assert.Contains(t, string(steps[0].Projection), "PLANT-summary care.f1root")
	rows, err := r.store.LedgerSince(ctx, "care.f1", 0, 0)
	require.NoError(t, err)
	var saw []string
	for _, e := range rows {
		if len(e.Payload) > 0 {
			saw = append(saw, e.Entry+":"+string(e.Payload))
		}
	}
	all := strings.Join(saw, "\n")
	assert.Contains(t, all, "PLANT-send care.f1root")
	assert.Contains(t, all, "PLANT-event care.f1root")
	assert.NotContains(t, all, "care.root")

	// the origin is as it was
	o, err := r.store.GetAgent(ctx, r.root.ID)
	require.NoError(t, err)
	assert.Contains(t, string(o.State), `"owner":"care.root"`)
	osteps, err := r.store.LoadSteps(ctx, r.root.ID, 1)
	require.NoError(t, err)
	assert.Contains(t, string(osteps[0].Entries), "PLANT-record care.root")

	// and nothing of it is in clear in the store beneath
	var raw strings.Builder
	for _, sid := range []string{r.ses.ID, "care.f1"} {
		for _, v := range []any{
			must(r.inner.LedgerSince(ctx, sid, 0, 0)), must(r.inner.ListAgents(ctx, sid)),
			must(r.inner.SessionSnapshot(ctx, domain.SnapshotQuery{SessionIDs: []string{sid}, Ledger: true, Steps: true}))} {
			j, err := json.Marshal(v)
			require.NoError(t, err)
			raw.Write(j)
		}
	}
	for _, p := range planted {
		assert.NotContains(t, raw.String(), p, "the store holds %s in clear", p)
	}
}

// A fork of a fork renames once: the second fork's values hold the second
// fork's ids and no other.
func TestAForkOfASealedForkRenamesOnce(t *testing.T) {
	r := newRig(t)
	r.commitNaming(t)
	ctx := context.Background()
	f1, err := r.store.ForkSession(ctx, domain.ForkCmd{Content: owner, From: r.ses.ID, At: r.head(t), NewID: "care.f1",
		AgentIDs: map[string]string{r.root.ID: "care.f1root"}, By: "op"}, t0)
	require.NoError(t, err)
	rows, err := r.store.LedgerSince(ctx, f1.ID, 0, 0)
	require.NoError(t, err)
	var at int64
	for _, e := range rows {
		if e.ForkPoint {
			at = e.Pos
		}
	}
	_, err = r.store.ForkSession(ctx, domain.ForkCmd{Content: owner, From: f1.ID, At: at, NewID: "care.f2",
		AgentIDs: map[string]string{"care.f1root": "care.f2root"}, By: "op"}, t0)
	require.NoError(t, err)
	steps, err := r.store.LoadSteps(ctx, "care.f2root", 1)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	assert.Contains(t, string(steps[0].Entries), "PLANT-record care.f2root")
	assert.NotContains(t, string(steps[0].Entries), "care.f1root")
	assert.NotContains(t, string(steps[0].Entries), "care.root")
}

// A fork that states another scope than its origin's is refused before any
// value is read under a key it does not hold.
func TestAForkStatingAnotherScopeIsRefused(t *testing.T) {
	r := newRig(t)
	r.commitNaming(t)
	_, err := r.store.ForkSession(context.Background(), domain.ForkCmd{Content: domain.ContentOwner{App: "care", Partition: "other"}, From: r.ses.ID, At: r.head(t),
		NewID: "care.f1", AgentIDs: map[string]string{r.root.ID: "care.f1root"}, By: "op"}, t0)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeContentScopeMismatch), "%v", err)
}

// A fork at a position that ends no write is refused with the nearest ends,
// as the store beneath refuses it.
func TestASealedForkAtNoWriteEndIsRefusedWithTheNearestEnds(t *testing.T) {
	r := newRig(t)
	r.commitNaming(t)
	_, err := r.store.ForkSession(context.Background(), domain.ForkCmd{Content: owner, From: r.ses.ID, At: 2,
		NewID: "care.f1", AgentIDs: map[string]string{r.root.ID: "care.f1root"}, By: "op"}, t0)
	require.Error(t, err)
	before, after := domain.ForkPointsOf(err)
	assert.Less(t, before, int64(2))
	assert.Greater(t, after, int64(2))
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
