package sealed_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	mem "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/memory/sealed"
	"github.com/loaapp/arbor/module/memory/store/memory"
)

var t0 = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

const (
	plantDesc = "PLANT-description: the customer's card ends 4111"
	plantBody = "PLANT-body: lives at 12 Elm Street, allergic to penicillin"
)

func call(id string) mem.Call {
	return mem.Call{App: "app", Session: "s1", By: "a1", ID: id, At: t0}
}

func TestANoteIsSealedAtRestAndOpenedOnRead(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	rig := sealtest.New()
	s := sealed.Wrap(inner, rig.Sealer)

	ref := mem.Ref{App: "app", Session: "s1", Among: mem.AmongActor, Owner: "a1", Key: "pet"}
	_, err := s.Put(ctx, mem.Write{Ref: ref, Description: plantDesc, Text: plantBody, Call: call("c1")})
	require.NoError(t, err)

	raw, ok, err := inner.Get(ctx, ref)
	require.NoError(t, err)
	require.True(t, ok)
	assert.NotContains(t, raw.Description, "PLANT", "the stored description holds no plaintext")
	assert.NotContains(t, raw.Text, "PLANT", "the stored body holds no plaintext")
	assert.True(t, domain.IsSealed(raw.Description) && domain.IsSealed(raw.Text))
	assert.Equal(t, "pet", raw.Key, "the key stays clear (owner D5)")

	got, ok, err := s.Get(ctx, ref)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, plantDesc, got.Description)
	assert.Equal(t, plantBody, got.Text)
	list, err := s.List(ctx, mem.Filter{App: "app", Sessions: []string{"s1"}})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, plantBody, list[0].Text)
}

func TestTheSameWriteStoresNothing(t *testing.T) {
	ctx := context.Background()
	s := sealed.Wrap(memory.New(), sealtest.New().Sealer)
	ref := mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "k"}
	r1, err := s.Put(ctx, mem.Write{Ref: ref, Description: "d", Text: "same", Call: call("c1")})
	require.NoError(t, err)
	assert.True(t, r1.Written)
	r2, err := s.Put(ctx, mem.Write{Ref: ref, Description: "d", Text: "same", Call: call("c2")})
	require.NoError(t, err)
	assert.True(t, r2.Unchanged, "random sealing must not make an unchanged write a new version")
	assert.Equal(t, r1.Version, r2.Version)
	r3, err := s.Put(ctx, mem.Write{Ref: ref, Description: "d", Text: "other", Call: call("c3")})
	require.NoError(t, err)
	assert.True(t, r3.Written)
	assert.Equal(t, r1.Version+1, r3.Version)
}

func TestEachNoteIsSealedUnderItsOwnScope(t *testing.T) {
	ctx := context.Background()
	rig := sealtest.NewWith(sealtest.Sessions{App: "app", Partition: "p1", Rows: map[string]domain.Session{
		"s2": {ID: "s2", App: "app", Partition: "p2"},
	}})
	inner := memory.New()
	s := sealed.Wrap(inner, rig.Sealer)
	refs := map[string]mem.Ref{
		"app/app/partition/p1": {App: "app", Session: "s1", Among: mem.AmongAll, Key: "a"},
		"app/app/partition/p2": {App: "app", Session: "s2", Among: mem.AmongAll, Key: "a"},
		"app/app/partition/p3": {App: "app", Partition: "p3", Among: mem.AmongAll, Key: "a"},
		"app/app":              {App: "app", Among: mem.AmongAll, Key: "a"},
	}
	for want, ref := range refs {
		_, err := s.Put(ctx, mem.Write{Ref: ref, Text: "body of " + want, Call: mem.Call{App: "app", Session: ref.Session, By: "op", At: t0}})
		require.NoError(t, err)
		raw, _, err := inner.Get(ctx, ref)
		require.NoError(t, err)
		sealedText, err := domain.ParseSealed(raw.Text)
		require.NoError(t, err)
		assert.Equal(t, domain.ScopeKey(want), sealedText.Scope, "%+v", ref)
	}
}

func TestANoteOfAnotherScopeDoesNotOpen(t *testing.T) {
	ctx := context.Background()
	rig := sealtest.New()
	inner := memory.New()
	s := sealed.Wrap(inner, rig.Sealer)
	ref := mem.Ref{App: "app", Partition: "p1", Among: mem.AmongAll, Key: "k"}
	_, err := s.Put(ctx, mem.Write{Ref: ref, Text: "mine", Call: mem.Call{App: "app", By: "op", At: t0}})
	require.NoError(t, err)

	// the same bytes planted under another partition's row: sealed under p1, read as p2's
	raw, _, err := inner.Get(ctx, ref)
	require.NoError(t, err)
	other := mem.Ref{App: "app", Partition: "p2", Among: mem.AmongAll, Key: "k"}
	_, err = inner.Put(ctx, mem.Write{Ref: other, Text: raw.Text, Call: mem.Call{App: "app", By: "op", At: t0}})
	require.NoError(t, err)
	_, _, err = s.Get(ctx, other)
	assert.True(t, domain.HasCode(err, domain.CodeContentScope), "%v", err)
}

func TestAPlainNoteIsRefusedOnASealedNode(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Sealer)
	ref := mem.Ref{App: "app", Partition: "p1", Among: mem.AmongAll, Key: "k"}
	_, err := inner.Put(ctx, mem.Write{Ref: ref, Text: "plaintext", Call: mem.Call{App: "app", By: "op", At: t0}})
	require.NoError(t, err)
	_, _, err = s.Get(ctx, ref)
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
	_, err = s.List(ctx, mem.Filter{App: "app", Partitions: []string{"p1"}})
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
}

func TestADestroyedPartitionKeyMakesItsNotesUnreadable(t *testing.T) {
	ctx := context.Background()
	rig := sealtest.New()
	s := sealed.Wrap(memory.New(), rig.Sealer)
	ref := mem.Ref{App: "app", Partition: "p1", Among: mem.AmongAll, Key: "k"}
	_, err := s.Put(ctx, mem.Write{Ref: ref, Text: PLANT(), Call: mem.Call{App: "app", By: "op", At: t0}})
	require.NoError(t, err)
	require.NoError(t, rig.Cipher.Destroy(ctx, domain.PartitionScope("app", "p1")))
	_, _, err = s.Get(ctx, ref)
	assert.True(t, domain.HasCode(err, "not_found.cipher_key"), "%v", err)
}

func PLANT() string { return plantBody }

func TestACopyAcrossScopesIsRefused(t *testing.T) {
	ctx := context.Background()
	rig := sealtest.NewWith(sealtest.Sessions{App: "app", Partition: "p1", Rows: map[string]domain.Session{
		"s2": {ID: "s2", App: "app", Partition: "p2"},
		"s3": {ID: "s3", App: "app", Partition: "p1"},
	}})
	s := sealed.Wrap(memory.New(), rig.Sealer)
	ref := mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "k"}
	_, err := s.Put(ctx, mem.Write{Ref: ref, Text: "x", Call: call("c1")})
	require.NoError(t, err)
	err = s.CopySession(ctx, "app", "s1", "s2", nil, time.Time{})
	assert.True(t, domain.HasCode(err, domain.CodeContentScopeMismatch), "%v", err)
	require.NoError(t, s.CopySession(ctx, "app", "s1", "s3", nil, time.Time{}))
	got, ok, err := s.Get(ctx, mem.Ref{App: "app", Session: "s3", Among: mem.AmongAll, Key: "k"})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "x", got.Text)
}

func TestTheCallsRequestDigestIsSealedAtRest(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Sealer)
	ref := mem.Ref{App: "app", Session: "s1", Among: mem.AmongAll, Key: "k"}
	c := call("c1")
	c.Digest = "sha-of-the-request-text"
	r, err := s.Put(ctx, mem.Write{Ref: ref, Text: "x", Call: c})
	require.NoError(t, err)
	assert.Equal(t, "sha-of-the-request-text", r.Digest, "the caller sees the digest it gave")

	// a repeat of the call hands the first request's digest back, so another request is told
	c.Digest = "another-request"
	r, err = s.Put(ctx, mem.Write{Ref: ref, Text: "y", Call: c})
	require.NoError(t, err)
	assert.Equal(t, "sha-of-the-request-text", r.Digest)

	// what the store holds is not the caller's hash
	raw, err := inner.Put(ctx, mem.Write{Ref: ref, Text: "x", Call: c})
	require.NoError(t, err)
	assert.True(t, domain.IsSealed(raw.Digest), raw.Digest)
}
