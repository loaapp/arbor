package sealed_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	art "github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/artifacts/sealed"
	"github.com/loaapp/arbor/module/artifacts/store/memory"
)

var t0 = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

const plant = `{"hp":7,"note":"PLANT-the player's home address is 12 Elm Street"}`

func version(scope, call string, patch string) art.Version {
	return art.Version{ID: art.ID{App: "app", Scope: scope, Kind: "sheet", Name: "hero"}, Ref: "art_x", Bytes: 3, CreatedBy: "a1",
		Patch: json.RawMessage(patch), CallID: call, CreatedAt: t0}
}

func TestAPatchIsSealedAtRestAndOpenedOnRead(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Sealer)
	got, stored, err := s.Put(ctx, version(art.SessionScope("s1"), "c1", plant), nil)
	require.NoError(t, err)
	require.True(t, stored)
	assert.JSONEq(t, plant, string(got.Patch), "the version Put returns is opened")

	raw, err := inner.Get(ctx, got.ID, 0)
	require.NoError(t, err)
	assert.NotContains(t, string(raw.Patch), "PLANT")
	assert.Equal(t, "hero", raw.Name, "the name stays clear")
	assert.Equal(t, "art_x", raw.Ref)

	v, err := s.Get(ctx, got.ID, 0)
	require.NoError(t, err)
	assert.JSONEq(t, plant, string(v.Patch))
	list, err := s.List(ctx, art.Filter{App: "app"})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.JSONEq(t, plant, string(list[0].Patch))
	vs, err := s.Versions(ctx, got.ID)
	require.NoError(t, err)
	assert.JSONEq(t, plant, string(vs[0].Patch))
}

func TestEachScopeKeyIsSealedUnderItsPlacement(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.NewWith(sealtest.Sessions{App: "app", Partition: "p1"}).Sealer)
	for key, want := range map[string]domain.ScopeKey{
		art.SessionScope("s1") + "/sub": domain.PartitionScope("app", "p1"),
		art.PartitionScope("p9"):        domain.PartitionScope("app", "p9"),
		art.ScopeApp:                    domain.AppScope("app"),
	} {
		got, _, err := s.Put(ctx, version(key, "c-"+key, plant), nil)
		require.NoError(t, err)
		raw, err := inner.Get(ctx, got.ID, 0)
		require.NoError(t, err)
		var text string
		require.NoError(t, json.Unmarshal(raw.Patch, &text))
		p, err := domain.ParseSealed(text)
		require.NoError(t, err)
		assert.Equal(t, want, p.Scope, key)
	}
}

func TestAPlainPatchIsRefused(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Sealer)
	v, _, err := inner.Put(ctx, version(art.ScopeApp, "c1", plant), nil)
	require.NoError(t, err)
	_, err = s.Get(ctx, v.ID, 0)
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
	_, err = s.List(ctx, art.Filter{App: "app"})
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
}

func TestAPatchOfAnotherScopeDoesNotOpen(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Sealer)
	a, _, err := s.Put(ctx, version(art.PartitionScope("p1"), "c1", plant), nil)
	require.NoError(t, err)
	raw, err := inner.Get(ctx, a.ID, 0)
	require.NoError(t, err)
	moved := version(art.PartitionScope("p2"), "c2", "")
	moved.Patch = raw.Patch
	_, _, err = inner.Put(ctx, moved, nil)
	require.NoError(t, err)
	_, err = s.Get(ctx, moved.ID, 0)
	assert.True(t, domain.HasCode(err, domain.CodeContentScope), "%v", err)
}

func TestADestroyedKeyMakesPatchesUnreadable(t *testing.T) {
	ctx := context.Background()
	rig := sealtest.New()
	s := sealed.Wrap(memory.New(), rig.Sealer)
	a, _, err := s.Put(ctx, version(art.PartitionScope("p1"), "c1", plant), nil)
	require.NoError(t, err)
	require.NoError(t, rig.Cipher.Destroy(ctx, domain.PartitionScope("app", "p1")))
	_, err = s.Get(ctx, a.ID, 0)
	assert.True(t, domain.HasCode(err, "not_found.cipher_key"), "%v", err)
}

func TestACopyAcrossScopesIsRefused(t *testing.T) {
	ctx := context.Background()
	rig := sealtest.NewWith(sealtest.Sessions{App: "app", Partition: "p1", Rows: map[string]domain.Session{
		"s2": {ID: "s2", App: "app", Partition: "p2"},
	}})
	s := sealed.Wrap(memory.New(), rig.Sealer)
	_, _, err := s.Put(ctx, version(art.SessionScope("s1"), "c1", plant), nil)
	require.NoError(t, err)
	err = s.CopySession(ctx, "app", "s1", "s2", time.Time{})
	assert.True(t, domain.HasCode(err, domain.CodeContentScopeMismatch), "%v", err)
	require.NoError(t, s.CopySession(ctx, "app", "s1", "s3", time.Time{}))
	got, err := s.Get(ctx, art.ID{App: "app", Scope: art.SessionScope("s3"), Kind: "sheet", Name: "hero"}, 0)
	require.NoError(t, err)
	assert.JSONEq(t, plant, string(got.Patch))
}
