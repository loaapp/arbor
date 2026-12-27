package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The scope a write names (docs/2026-12-26-design-content-encryption.md
// §3.3, D4): a write that carries content states its session and the app
// and partition that session's content is sealed under, and every store
// refuses a stated scope that is not the session row's, as
// conflict.content_scope, before anything is written. A write that states
// none is not checked (a sealing decorator refuses it, the store has
// nothing to compare).

var contentScopeScenarios = map[string]func(*testing.T, SessionsStore){
	"ContentScopeOnACommit":                 testContentScopeOnACommit,
	"ContentScopeOnAMessage":                testContentScopeOnAMessage,
	"ContentScopeOnAnEvent":                 testContentScopeOnAnEvent,
	"ContentScopeOnAJoin":                   testContentScopeOnAJoin,
	"ContentScopeOnAnInstance":              testContentScopeOnAnInstance,
	"ContentScopeOnACreate":                 testContentScopeOnACreate,
	"ContentScopeOnAFork":                   testContentScopeOnAFork,
	"ContentScopeOnAnImportIsTheOrigins":    testContentScopeOnAnImport,
	"ContentScopeStatedNowhereIsNotRefused": testContentScopeStatedNowhere,
}

// scopedForest is a created, booted session of app care in partition p:
// its content scope is app/care/partition/p.
func scopedForest(t *testing.T, s SessionsStore, name string) (forest, domain.ContentOwner) {
	t.Helper()
	f := partitionForest(id(name), "p", domain.PartitionMany, T0())
	require.NoError(t, createIn(context.Background(), s, f))
	return f, domain.ContentOwner{App: "care", Partition: "p"}
}

func refusedByScope(t *testing.T, err error, what string) {
	t.Helper()
	require.Error(t, err, what)
	assert.True(t, domain.HasCode(err, domain.CodeContentScopeMismatch), "%s: want %s, got %v", what, domain.CodeContentScopeMismatch, err)
	assert.False(t, domain.IsRetryable(err), what)
}

// otherScopes are the scopes a write of f's session must not state.
func otherScopes(own domain.ContentOwner) map[string]domain.ContentOwner {
	return map[string]domain.ContentOwner{
		"another app":       {App: "other", Partition: own.Partition},
		"another partition": {App: own.App, Partition: "q"},
		"no partition":      {App: own.App},
	}
}

func ledgerHead(t *testing.T, s domain.Ledger, sessionID string) int64 {
	t.Helper()
	rows, err := s.LedgerSince(context.Background(), sessionID, 0, 0)
	require.NoError(t, err)
	if len(rows) == 0 {
		return 0
	}
	return rows[len(rows)-1].Pos
}

// testContentScopeOnACommit: a commit that names another session than its
// agent's, or another scope than its session's, is refused and writes
// nothing; the commit that names its own goes through.
func testContentScopeOnACommit(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f, own := scopedForest(t, s, "csc")
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	commit := func(sessionID string, owner domain.ContentOwner) domain.StepCommit {
		return domain.StepCommit{SessionID: sessionID, Content: owner, AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentRunning, Done: true}}
	}
	head := ledgerHead(t, s, f.session.ID)
	refusedByScope(t, s.CommitStep(ctx, commit(f.two.SessionID+"-other", own), T0()), "another session")
	for name, o := range otherScopes(own) {
		refusedByScope(t, s.CommitStep(ctx, commit(f.session.ID, o), T0()), name)
	}
	steps, err := s.LoadSteps(ctx, f.one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	assert.Empty(t, steps, "a refused commit wrote no step")
	assert.Equal(t, head, ledgerHead(t, s, f.session.ID), "a refused commit wrote nothing to the ledger")
	require.NoError(t, s.CommitStep(ctx, commit(f.session.ID, own), T0()), "its own session and scope")
	steps, err = s.LoadSteps(ctx, f.one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, steps, 1)
}

// testContentScopeOnAMessage: a message that states another scope than its
// session's is refused and stored nowhere.
func testContentScopeOnAMessage(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f, own := scopedForest(t, s, "csm")
	bootAgent(t, s, f.one, T0())
	msg := func(owner domain.ContentOwner, name string) domain.Message {
		return domain.Message{ID: id(name), SessionID: f.session.ID, ToAgent: f.one.ID, Kind: domain.KindUserMsg,
			Payload: raw(`{"text":"hi"}`), DeliverAt: T0(), CreatedAt: T0(), Content: owner}
	}
	head := ledgerHead(t, s, f.session.ID)
	for name, o := range otherScopes(own) {
		_, _, err := s.InsertMessage(ctx, msg(o, "m-"+name), T0())
		refusedByScope(t, err, name)
	}
	assert.Equal(t, head, ledgerHead(t, s, f.session.ID))
	_, stored, err := s.InsertMessage(ctx, msg(own, "m-own"), T0())
	require.NoError(t, err)
	assert.True(t, stored)
}

// testContentScopeOnAnEvent: an event appended under another scope than
// the session's is refused, and so is the whole batch it sits in.
func testContentScopeOnAnEvent(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f, own := scopedForest(t, s, "cse")
	ev := func(owner domain.ContentOwner) domain.LedgerEvent {
		return domain.LedgerEvent{AgentID: f.one.ID, Kind: domain.LedgerEventGuardrailWarn, Payload: raw(`{}`), Content: owner}
	}
	head := ledgerHead(t, s, f.session.ID)
	for name, o := range otherScopes(own) {
		refusedByScope(t, s.AppendEvents(ctx, f.session.ID, []domain.LedgerEvent{ev(own), ev(o)}, T0()), name)
	}
	assert.Equal(t, head, ledgerHead(t, s, f.session.ID), "a refused batch wrote none of its events")
	require.NoError(t, s.AppendEvents(ctx, f.session.ID, []domain.LedgerEvent{ev(own)}, T0()))
	assert.Greater(t, ledgerHead(t, s, f.session.ID), head)
}

// testContentScopeOnAJoin: a participant joined under another scope than
// the session's is refused and does not join.
func testContentScopeOnAJoin(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f, own := scopedForest(t, s, "csj")
	p := func(owner domain.ContentOwner) domain.Participant {
		return domain.Participant{Role: "staff", Subject: "s-1", Audience: domain.AudienceEmployee, Name: "S", JoinedAt: T0(), Content: owner}
	}
	before := len(sessionRow(t, s, f.session.ID).Participants)
	for name, o := range otherScopes(own) {
		_, err := s.JoinParticipant(ctx, f.session.ID, p(o), 3)
		refusedByScope(t, err, name)
	}
	assert.Len(t, sessionRow(t, s, f.session.ID).Participants, before)
	got, err := s.JoinParticipant(ctx, f.session.ID, p(own), 3)
	require.NoError(t, err)
	assert.Equal(t, domain.ContentOwner{}, got.Content, "the scope is the write's, never stored or read back")
}

// testContentScopeOnAnInstance: an instance opened under another scope
// than its session's is refused and opens nothing.
func testContentScopeOnAnInstance(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f, own := scopedForest(t, s, "csi")
	inst := instance(f, "assist", "k1")
	for name, o := range otherScopes(own) {
		inst.Content = o
		_, _, err := s.EnsureRootInstance(ctx, inst, T0())
		refusedByScope(t, err, name)
	}
	agents, err := s.ListAgents(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Len(t, agents, 2, "no instance was opened")
	inst.Content = own
	_, created, err := s.EnsureRootInstance(ctx, inst, T0())
	require.NoError(t, err)
	assert.True(t, created)
}

// testContentScopeOnACreate: a session whose first message names another
// scope than the session's is not created.
func testContentScopeOnACreate(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := partitionForest(id("csn"), "p", domain.PartitionMany, T0())
	own := domain.ContentOwner{App: "care", Partition: "p"}
	for name, o := range otherScopes(own) {
		b := boot(f, f.one)
		b.Content = o
		err := s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{b, boot(f, f.two)}, nil)
		refusedByScope(t, err, name)
		_, err = s.GetSession(ctx, f.session.ID)
		assert.True(t, domain.HasCode(err, "not_found.session"), "%s: the refused session was not created: %v", name, err)
	}
	b := boot(f, f.one)
	b.Content = own
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{b, boot(f, f.two)}, nil))
}

// testContentScopeOnAFork: a fork states its origin's scope; another is
// refused and writes no session.
func testContentScopeOnAFork(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f, own := scopedForest(t, s, "csf")
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	binds, err := s.ListBindings(ctx, f.session.ID)
	require.NoError(t, err)
	mk := func(name string, owner domain.ContentOwner) domain.ForkCmd {
		cmd := domain.ForkCmd{Content: owner, From: f.session.ID, At: ledgerHead(t, s, f.session.ID), NewID: beside(f.session.ID, id(name)),
			AgentIDs: map[string]string{f.one.ID: id(name + "1"), f.two.ID: id(name + "2")}, BindingIDs: map[string]string{}, By: "op-1"}
		for _, b := range binds {
			cmd.BindingIDs[b.ID] = id(name + "b")
		}
		return cmd
	}
	for name, o := range otherScopes(own) {
		cmd := mk("bad", o)
		_, err := s.ForkSession(ctx, cmd, T0().Add(time.Hour))
		refusedByScope(t, err, name)
		_, err = s.GetSession(ctx, cmd.NewID)
		assert.True(t, domain.HasCode(err, "not_found.session"), "%s: no fork was written: %v", name, err)
	}
	_, err = s.ForkSession(ctx, mk("good", own), T0().Add(time.Hour))
	require.NoError(t, err)
}

// testContentScopeOnAnImport: an import's scope is its origin's partition
// when the archive names one (the scope destroying the origin's key shreds),
// whatever app it is imported into.
func testContentScopeOnAnImport(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	arc, _ := partitionedArchive(t, s, "order-9")
	origin := domain.ContentOwner{App: "care", Partition: "order-9"}
	cmd := importCmd(arc)
	cmd.App = "other"
	for name, o := range map[string]domain.ContentOwner{
		"the importing app":      {App: "other"},
		"the origin's app alone": {App: "care"},
		"another partition":      {App: "care", Partition: "q"},
	} {
		bad := cmd
		bad.Content = o
		_, err := s.ImportSession(ctx, bad, T0().Add(2*time.Hour))
		refusedByScope(t, err, name)
		_, err = s.GetSession(ctx, cmd.NewID)
		assert.True(t, domain.HasCode(err, "not_found.session"), "%s: nothing was imported: %v", name, err)
	}
	cmd.Content = origin
	ses, err := s.ImportSession(ctx, cmd, T0().Add(2*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, origin, domain.ContentOwnerOf(ses))
}

// testContentScopeStatedNowhere: a write that states no session and no
// scope is as it was: stores check what is stated and nothing else.
func testContentScopeStatedNowhere(t *testing.T, s SessionsStore) {
	f, _ := scopedForest(t, s, "csz")
	bootAgent(t, s, f.one, T0())
	_, _, err := s.InsertMessage(context.Background(), domain.Message{ID: id("z"), SessionID: f.session.ID, ToAgent: f.one.ID,
		Kind: domain.KindUserMsg, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err)
}
