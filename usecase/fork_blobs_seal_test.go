package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/artifact"
	"github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// rows is the sessions a sealing artifact store reads a home's scope from:
// the ones written, and not the fork's or the import's, whose blobs go in
// before its row.
type rows map[string]domain.Session

func (r rows) GetSession(_ context.Context, id string) (domain.Session, error) {
	if s, ok := r[id]; ok {
		return s, nil
	}
	return domain.Session{}, domain.NotFound("session", id)
}

// A fork's own blobs are written before its session row: a sealing store
// cannot resolve the new home's scope from a row that is not there, so the
// fork states it (C5's hazard, fixed by C4). The copied and the re-keyed
// documents both land sealed under the origin's scope and read back; the
// origin's home is left alone; a scope that is not the row's is refused.
func TestAForkWritesItsBlobsBeforeItsRowOnASealingStore(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	clock := ciphertest.NewClock(now)
	origin := domain.Session{ID: "rpg.s1", App: "rpg", Partition: "vale"}
	sessions := rows{origin.ID: origin}
	inner := memory.NewArtifactStore()
	ciph := cipher.New(ciphertest.NewFake(clock), clock)
	arts := artifact.Seal(inner, ciph, artifact.HomeScopes(sessions))
	scope := domain.ContentOwnerOf(origin).Scope()
	hasher := domain.StateHasher{Digester: ciph, Scope: scope}

	doc := domain.StateDocument([]byte(`{"owner":"rpg.root"}`))
	put, err := arts.Put(ctx, origin.ID, domain.StateMIME, doc, domain.StateDocCreatedBy, now)
	require.NoError(t, err)
	shared, err := arts.Put(ctx, origin.ID, "image/png", []byte("a scan"), "u", now)
	require.NoError(t, err)

	re := domain.StateDocument([]byte(`{"owner":"rpg.f1root"}`))
	newHash, err := hasher.Hash(ctx, []byte(`{"owner":"rpg.f1root"}`))
	require.NoError(t, err)
	oldHash, err := hasher.Hash(ctx, []byte(`{"owner":"rpg.root"}`))
	require.NoError(t, err)
	refs := []usecase.ForkRef{{Ref: put.Ref, Required: true, What: "a state"}, {Ref: shared.Ref, Required: true, What: "an upload"}}
	rekeyed := usecase.ForkRekeyed{oldHash: {Doc: re, NewHash: newHash}}

	// without the scope stated the new home has none to resolve
	_, err = usecase.WriteForkBlobs(ctx, arts, origin.ID, "rpg.f1", refs, rekeyed, clock)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "not_found"), "the new home has no row to resolve a scope from: %v", err)

	n, err := usecase.WriteForkBlobsIn(ctx, arts, scope, origin.ID, "rpg.f1", refs, rekeyed, clock)
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	// the fork's row is written: its home reads, the copy and the re-keyed doc
	sessions["rpg.f1"] = domain.Session{ID: "rpg.f1", App: "rpg", Partition: "vale"}
	_, got, err := arts.Get(ctx, "rpg.f1", shared.Ref)
	require.NoError(t, err)
	assert.Equal(t, "a scan", string(got))
	_, got, err = arts.Get(ctx, "rpg.f1", domain.StateRef(newHash))
	require.NoError(t, err)
	assert.JSONEq(t, `{"owner":"rpg.f1root"}`, string(got))
	_, got, err = arts.Get(ctx, origin.ID, put.Ref)
	require.NoError(t, err)
	assert.JSONEq(t, `{"owner":"rpg.root"}`, string(got), "the origin's document is as it was")

	// a stated scope that is not the row's is refused, as every content write's is
	_, err = usecase.WriteForkBlobsIn(ctx, arts, domain.PartitionScope("rpg", "other"), origin.ID, "rpg.f1", refs[1:], nil, clock)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeContentScopeMismatch), "%v", err)
}

// A store that seals nothing ignores the scope a fork states.
func TestAForkOnAPlainStoreIgnoresTheStatedScope(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	arts := memory.NewArtifactStore()
	shared, err := arts.Put(ctx, "o", "image/png", []byte("a scan"), "u", now)
	require.NoError(t, err)
	n, err := usecase.WriteForkBlobsIn(ctx, arts, domain.AppScope("rpg"), "o", "f", []usecase.ForkRef{{Ref: shared.Ref, Required: true, What: "an upload"}}, nil, ciphertest.NewClock(now))
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}
