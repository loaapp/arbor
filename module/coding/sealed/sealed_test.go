package sealed_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/host"
	"github.com/loaapp/arbor/module/coding/sealed"
	"github.com/loaapp/arbor/module/coding/store/memory"
)

var t0 = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

const plant = "PLANT-the customer's token ghp_abc and rm -rf /home/ana"

func ws() coding.Workspace {
	return coding.Workspace{Actor: "w1", Session: "s1", App: "app", Partition: "p1", Name: "ws", State: coding.StateOpen, OpenedAt: t0,
		Host: coding.HostPlacement{State: coding.HostLost, Reason: plant, SaveCause: plant, Generation: 1}}
}

func TestErrorTextsAreSealedAtRestAndOpenedOnRead(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Sealer)

	got, created, err := s.Create(ctx, ws())
	require.NoError(t, err)
	require.True(t, created)
	assert.Equal(t, plant, got.Host.Reason)
	raw, err := inner.Get(ctx, "w1")
	require.NoError(t, err)
	assert.NotContains(t, raw.Host.Reason+raw.Host.SaveCause, "PLANT")
	assert.True(t, domain.IsSealed(raw.Host.Reason) && domain.IsSealed(raw.Host.SaveCause))
	assert.Equal(t, "ws", raw.Name, "names stay clear")

	back, err := s.Get(ctx, "w1")
	require.NoError(t, err)
	assert.Equal(t, plant, back.Host.SaveCause)
	list, err := s.List(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, plant, list[0].Host.Reason)
	del, found, err := s.Delete(ctx, "w1")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, plant, del.Host.Reason, "a deleted row is returned opened")

	// SetHost seals too
	_, _, err = s.Create(ctx, ws())
	require.NoError(t, err)
	cur, err := s.Get(ctx, "w1")
	require.NoError(t, err)
	to := cur.Host
	to.Reason = plant + " again"
	w, swapped, err := s.SetHost(ctx, "w1", cur.Host.Version, to)
	require.NoError(t, err)
	require.True(t, swapped)
	assert.Equal(t, plant+" again", w.Host.Reason)
	raw, err = inner.Get(ctx, "w1")
	require.NoError(t, err)
	assert.NotContains(t, raw.Host.Reason, "PLANT")
}

func TestAPatternOutcomeAndCauseAreSealed(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Sealer)
	_, _, err := s.Create(ctx, coding.Workspace{Actor: "w1", Session: "s1", App: "app", Partition: "p1", Name: "ws", State: coding.StateOpen, OpenedAt: t0})
	require.NoError(t, err)

	require.NoError(t, s.AddWait(ctx, host.Wait{ID: "k1", Actor: "w1", Session: "s1", Process: "p", Pattern: plant, Deadline: t0}))
	rawWaits, err := inner.ListWaits(ctx, "w1")
	require.NoError(t, err)
	assert.NotContains(t, rawWaits[0].Pattern, "PLANT")
	waits, err := s.ListWaits(ctx, "w1")
	require.NoError(t, err)
	assert.Equal(t, plant, waits[0].Pattern)
	due, err := s.DueWaits(ctx, t0.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, plant, due[0].Pattern)

	_, _, err = s.RecordCall(ctx, coding.CallRecord{Actor: "w1", Session: "s1", CallID: "c1", Holder: "n1", Until: t0.Add(time.Minute), At: t0, Attempts: 1})
	require.NoError(t, err)
	require.NoError(t, s.EndCall(ctx, "w1", "c1", "n1", plant))
	kept, _, err := s.RecordCall(ctx, coding.CallRecord{Actor: "w1", Session: "s1", CallID: "c1", Holder: "n2", Until: t0.Add(time.Hour), At: t0.Add(time.Hour), Attempts: 1})
	require.NoError(t, err)
	assert.Equal(t, plant, kept.Outcome)

	require.NoError(t, s.OweDestroy(ctx, coding.OwedDestroy{Backend: "docker", Handle: "h1", Actor: "w1", Session: "s1", FirstFailure: t0, NextAttempt: t0, Cause: plant}))
	require.NoError(t, s.DestroyAttempted(ctx, "docker", "h1", t0, plant+" 2"))
	rawOwed, err := inner.OwedDestroys(ctx)
	require.NoError(t, err)
	assert.NotContains(t, rawOwed[0].Cause, "PLANT")
	owed, err := s.OwedDestroys(ctx)
	require.NoError(t, err)
	assert.Equal(t, plant+" 2", owed[0].Cause)
}

func TestAnApprovalIsKeptByItsKeyedDigestNeverItsText(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	rig := sealtest.New()
	s := sealed.Wrap(inner, rig.Sealer)
	require.NoError(t, s.RememberApproval(ctx, "s1", plant, "ana", t0))
	by, ok, err := s.Approval(ctx, "s1", plant)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "ana", by)
	_, ok, err = s.Approval(ctx, "s1", plant+"x")
	require.NoError(t, err)
	assert.False(t, ok)
	_, ok, err = inner.Approval(ctx, "s1", plant)
	require.NoError(t, err)
	assert.False(t, ok, "the key's text is nowhere in the store")

	// another session's scope holds another digest: one key, two scopes, no match
	other := sealed.Wrap(inner, sealtest.NewWith(sealtest.Sessions{App: "app", Partition: "p2"}).Sealer)
	_, ok, err = other.Approval(ctx, "s1", plant)
	require.NoError(t, err)
	assert.False(t, ok, "digests are never compared across scopes")
}

func TestAPlainTextIsRefusedAndADestroyedKeyIsUnreadable(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	rig := sealtest.New()
	s := sealed.Wrap(inner, rig.Sealer)
	_, _, err := inner.Create(ctx, ws()) // a plain row planted under the codec
	require.NoError(t, err)
	_, err = s.Get(ctx, "w1")
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)

	inner2 := memory.New()
	s2 := sealed.Wrap(inner2, rig.Sealer)
	_, _, err = s2.Create(ctx, ws())
	require.NoError(t, err)
	require.NoError(t, rig.Cipher.Destroy(ctx, domain.PartitionScope("app", "p1")))
	_, err = s2.Get(ctx, "w1")
	assert.True(t, domain.HasCode(err, "not_found.cipher_key"), "%v", err)
}

func TestARowThatNamesNoSessionIsRefused(t *testing.T) {
	s := sealed.Wrap(memory.New(), sealtest.New().Sealer)
	err := s.OweDestroy(context.Background(), coding.OwedDestroy{Backend: "d", Handle: "h", Cause: plant})
	assert.True(t, domain.HasCode(err, domain.CodeContentScopeMismatch), "%v", err)
}
