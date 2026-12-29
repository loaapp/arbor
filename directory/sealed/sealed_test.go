package sealed_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/directory/sealed"
	"github.com/loaapp/arbor/directory/store/memory"
	"github.com/loaapp/arbor/domain"
)

var t0 = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

const (
	plantName = "PLANT-Margaret Hollis"
	plantAttr = "PLANT-ward-7-oncology"
)

// An identity's name and attributes are personal data: the store under the
// codec holds none of it in clear, and a read through the codec gets it all
// back. The subject, the audience and the dates stay as they were.
func TestAnIdentityIsSealedAtRestAndOpenedOnRead(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Cipher)

	inv := directory.Invite{Code: "code-1", Subject: "u_a", Name: plantName, Audience: domain.AudienceEmployee,
		Attributes: map[string]string{"unit": plantAttr}, CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}
	require.NoError(t, s.PutInvite(ctx, inv, t0))
	id, err := s.RedeemInvite(ctx, "code-1", "", t0)
	require.NoError(t, err)
	assert.Equal(t, plantName, id.Name)
	assert.Equal(t, plantAttr, id.Attributes["unit"])

	raw, err := inner.GetIdentity(ctx, "u_a")
	require.NoError(t, err)
	assert.NotContains(t, fmt.Sprint(raw), "PLANT", "what the store holds: %+v", raw)
	assert.True(t, domain.IsSealed(raw.Name))
	assert.Equal(t, "u_a", raw.Subject, "the sign-in's key stays clear")
	assert.Equal(t, domain.AudienceEmployee, raw.Audience)

	got, err := s.GetIdentity(ctx, "u_a")
	require.NoError(t, err)
	assert.Equal(t, plantName, got.Name)
	all, err := s.ListIdentities(ctx)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, map[string]string{"unit": plantAttr}, all[0].Attributes)
}

// The name a redeemer picks is sealed too, and is checked as the plain
// display name it is (the sealed text is longer than any name may be).
func TestARedeemersNameIsCheckedThenSealed(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Cipher)
	require.NoError(t, s.PutInvite(ctx, directory.Invite{Code: "c", Subject: "u_b", Audience: domain.AudienceCustomer, CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}, t0))

	_, err := s.RedeemInvite(ctx, "c", "bad\x00name", t0)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	id, err := s.RedeemInvite(ctx, "c", plantName, t0)
	require.NoError(t, err)
	assert.Equal(t, plantName, id.Name)
	raw, err := inner.GetIdentity(ctx, "u_b")
	require.NoError(t, err)
	assert.NotContains(t, raw.Name, "PLANT")
}

// A sealed node fails closed on a plain name or a plain attribute set, and a
// destroyed environment key leaves them unreadable, not missing.
func TestAPlainValueFailsClosedAndADestroyedKeyIsGone(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	rig := sealtest.New()
	s := sealed.Wrap(inner, rig.Cipher)

	require.NoError(t, inner.PutIdentity(ctx, directory.ManagedIdentity{Subject: "u_c", Name: plantName, Audience: domain.AudienceEmployee, InvitedAt: t0, CreatedAt: t0}))
	_, err := s.GetIdentity(ctx, "u_c")
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
	require.NoError(t, inner.PutIdentity(ctx, directory.ManagedIdentity{Subject: "u_d", Audience: domain.AudienceEmployee, Attributes: map[string]string{"unit": plantAttr}, InvitedAt: t0, CreatedAt: t0}))
	_, err = s.GetIdentity(ctx, "u_d")
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)

	require.NoError(t, s.PutIdentity(ctx, directory.ManagedIdentity{Subject: "u_e", Name: plantName, Audience: domain.AudienceEmployee, InvitedAt: t0, CreatedAt: t0}))
	require.NoError(t, rig.Cipher.Destroy(ctx, domain.EnvScope()))
	_, err = s.GetIdentity(ctx, "u_e")
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "%v", err)
}
