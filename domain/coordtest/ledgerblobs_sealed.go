package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// LedgerBlobsSealed is LedgerBlobs for a store that seals (the codec of
// content/kernel over a store): a fork cannot share the bytes that name an
// actor, since the ids inside them are renamed by the codec and the blob is
// named by the keyed digest of what it holds, so the fork writes those blobs
// of its own and shares the rest. The garbage rule is the same: a removal
// takes the blobs no remaining row names, the shared ones stay while a row
// names them, the fork's own go with it. blobs counts the store's ledger
// blobs beneath the codec; run it on a fresh store.
func LedgerBlobsSealed(t *testing.T, s SessionsStore, blobs func() int) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	one := fx.f.one
	later := T0().Add(3 * time.Minute)
	_, _, err := s.InsertMessage(ctx, userMsg(fx.f, one, "who", later), later)
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, later)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[{"type":"message","text":"asked ` + fx.child.ID + `"}]`), Consumed: seqs(c.Due), Done: true,
		Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(`{"text":"asked","who":"` + fx.child.ID + `"}`)})}}}, later))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	origin, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	inOrigin := blobs()
	require.NotZero(t, inOrigin)

	// the fork writes the blobs that name the child (its step's entries, its
	// outbox payload) anew, renamed, and shares every other
	cmd, ids := fx.forkCmd(origin[len(origin)-1].Pos)
	f1, err := s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	withF1 := blobs()
	own1 := withF1 - inOrigin
	assert.GreaterOrEqual(t, own1, 2, "the fork's step and outbox row name its child: their bytes are its own")
	fOne := ids[one.ID]
	assertForkReads(t, s, f1.ID, fOne, fx.child.ID, ids[fx.child.ID])

	// a fork of the fork renames once more, and only what names an actor
	fl, err := s.LedgerSince(ctx, f1.ID, 0, 0)
	require.NoError(t, err)
	agents, err := s.ListAgents(ctx, f1.ID)
	require.NoError(t, err)
	binds, err := s.ListBindings(ctx, f1.ID)
	require.NoError(t, err)
	ids2, bids2 := map[string]string{}, map[string]string{}
	for _, a := range agents {
		ids2[a.ID] = id("ff")
	}
	for _, b := range binds {
		bids2[b.ID] = id("ffbind")
	}
	now := T0().Add(time.Hour + time.Minute)
	f2, err := s.ForkSession(ctx, domain.ForkCmd{From: f1.ID, At: fl[len(fl)-1].Pos, NewID: beside(f1.ID, id("fork")), AgentIDs: ids2, BindingIDs: bids2, By: "op-2"}, now)
	require.NoError(t, err)
	withF2 := blobs()
	assert.Greater(t, withF2, withF1, "the fork of the fork names its own actors in what it copied")
	assertForkReads(t, s, f2.ID, ids2[fOne], fx.child.ID, ids2[ids[fx.child.ID]])

	// removals: a blob goes with the last row that names it, never before
	for _, sid := range []string{s1ID, f1.ID, f2.ID} {
		closeSession(t, s, sid, now.Add(time.Hour))
	}
	closed := blobs()
	deleted, err := s.DeleteSession(ctx, s1ID)
	require.NoError(t, err)
	require.True(t, deleted)
	assert.Less(t, blobs(), closed, "the origin's own bytes go with it")
	// both forks still read what they copied, the shared and their own
	assertForkReads(t, s, f1.ID, fOne, fx.child.ID, ids[fx.child.ID])
	assertForkReads(t, s, f2.ID, ids2[fOne], fx.child.ID, ids2[ids[fx.child.ID]])
	afterF1 := blobs()
	deleted, err = s.DeleteSession(ctx, f1.ID)
	require.NoError(t, err)
	require.True(t, deleted)
	assert.Less(t, blobs(), afterF1, "the first fork's own bytes go with it")
	assertForkReads(t, s, f2.ID, ids2[fOne], fx.child.ID, ids2[ids[fx.child.ID]])
	deleted, err = s.DeleteSession(ctx, f2.ID)
	require.NoError(t, err)
	require.True(t, deleted)
	assert.Zero(t, blobs(), "purging the last session leaves no blob")
}
