package sealed_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/outbound"
	"github.com/loaapp/arbor/module/outbound/sealed"
	"github.com/loaapp/arbor/module/outbound/store/memory"
	"github.com/loaapp/arbor/module/outbound/storetest"
)

const plant = "PLANT-https://hooks.example/secret-path?token=abc"

func cursor() outbound.Cursor {
	c := storetest.Cursor("s1", "sms")
	c.Target = domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: plant, Credential: "PLANT-credential",
		Headers: map[string]string{"X-Key": "PLANT-header"}, Types: []string{"reply"}}
	return c
}

func TestTheTargetAndErrorsAreSealedAtRest(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Sealer)
	require.NoError(t, s.Open(ctx, cursor()))

	raw, err := inner.Cursors(ctx, outbound.CursorQuery{Session: "s1"})
	require.NoError(t, err)
	require.Len(t, raw, 1)
	assert.True(t, domain.IsSealed(raw[0].Target.URL))
	assert.Empty(t, raw[0].Target.Credential)
	assert.Empty(t, raw[0].Target.Headers)
	assert.Equal(t, domain.OutboundWebhook, raw[0].Target.Kind, "the kind stays clear")
	assert.Equal(t, []string{"reply"}, raw[0].Target.Types)

	cs, err := s.Cursors(ctx, outbound.CursorQuery{Session: "s1"})
	require.NoError(t, err)
	assert.Equal(t, cursor().Target, cs[0].Target)

	at := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 1, At: at, Status: 410, Error: "PLANT-gone: " + plant, Dead: true}, at))
	rawA, err := inner.Attempts(ctx, "s1", 0)
	require.NoError(t, err)
	assert.NotContains(t, rawA[0].Error, "PLANT")
	rawC, err := inner.Cursors(ctx, outbound.CursorQuery{Session: "s1"})
	require.NoError(t, err)
	assert.NotContains(t, rawC[0].LastError, "PLANT")
	as, err := s.Attempts(ctx, "s1", 0)
	require.NoError(t, err)
	assert.Equal(t, "PLANT-gone: "+plant, as[0].Error)
	gs, err := s.DeadLetters(ctx, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, "PLANT-gone: "+plant, gs[0].LastError)
}

func TestAPlainTargetOrErrorIsRefused(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Sealer)
	require.NoError(t, inner.Open(ctx, cursor()))
	_, err := s.Cursors(ctx, outbound.CursorQuery{Session: "s1"})
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
}

func TestADestroyedSessionKeyMakesTheTargetUnreadable(t *testing.T) {
	ctx := context.Background()
	rig := sealtest.New()
	s := sealed.Wrap(memory.New(), rig.Sealer)
	require.NoError(t, s.Open(ctx, cursor()))
	require.NoError(t, rig.Cipher.Destroy(ctx, domain.PartitionScope("app", "p1")))
	_, err := s.Cursors(ctx, outbound.CursorQuery{Session: "s1"})
	assert.True(t, domain.HasCode(err, "not_found.cipher_key"), "%v", err)
}

func TestATargetSealedUnderAnotherScopeDoesNotOpen(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	a := sealed.Wrap(inner, sealtest.New().Sealer)
	require.NoError(t, a.Open(ctx, cursor()))
	// the same stored row read by a codec whose sessions are in another partition
	b := sealed.Wrap(inner, sealtest.NewWith(sealtest.Sessions{App: "app", Partition: "p2"}).Sealer)
	_, err := b.Cursors(ctx, outbound.CursorQuery{Session: "s1"})
	assert.True(t, domain.HasCode(err, domain.CodeContentScope) || domain.HasCode(err, "not_found.cipher_key") || domain.HasCode(err, domain.CodeContentOpen), "%v", err)
}
