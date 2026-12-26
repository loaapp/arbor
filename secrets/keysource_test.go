package secrets_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/secrets"
	secretsmem "github.com/loaapp/arbor/secrets/store/memory"
	"github.com/loaapp/arbor/secrets/storetest"
)

// The envelope cipher is a content key source and passes the content
// seam's contract, on the memory secret store (the SQLite and Postgres
// stores run it in their own packages).
func TestTheEnvelopeCipherPassesTheContentSuite(t *testing.T) {
	storetest.RunContent(t, func(*testing.T) secrets.Store { return secretsmem.New() })
}

// CipherOver turns any key source into the secret plane's cipher, and it
// passes the plane's own cipher behaviours: a record's id is bound, a
// rotation keeps old values readable.
func TestCipherOverASourceSealsTheSecretPlane(t *testing.T) {
	ctx := context.Background()
	clock := ciphertest.NewClock(t0())
	fake := ciphertest.NewFake(clock)
	c := secrets.CipherOver(fake, clock)
	scope := domain.PartitionScope("support", "acme")

	env, err := c.Encrypt(ctx, scope, "rec-1", []byte("tok-SECRET"))
	require.NoError(t, err)
	assert.Equal(t, "app/support/partition/acme#v1", env.KeyID)
	assert.NotContains(t, string(env.Data), "tok-SECRET")
	got, err := c.Decrypt(ctx, scope, "rec-1", env)
	require.NoError(t, err)
	assert.Equal(t, "tok-SECRET", string(got))

	_, err = c.Decrypt(ctx, scope, "rec-2", env)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "another record's id does not open it")
	_, err = c.Decrypt(ctx, domain.PartitionScope("support", "globex"), "rec-1", env)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "another scope does not open it")

	_, err = fake.Rotate(ctx, scope)
	require.NoError(t, err)
	clock.Advance(ciphertest.DefaultTTL + 1)
	next, err := c.Encrypt(ctx, scope, "rec-1", []byte("new"))
	require.NoError(t, err)
	assert.Equal(t, 2, next.Version)
	got, err = c.Decrypt(ctx, scope, "rec-1", env)
	require.NoError(t, err)
	assert.Equal(t, "tok-SECRET", string(got), "a value sealed before the rotation")

	// destroyed through the cipher: nothing opens, a later seal makes a new key
	require.NoError(t, c.Destroy(ctx, scope))
	_, err = c.Decrypt(ctx, scope, "rec-1", env)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey))
}

// The same cipher serves both seams from one key source.
func TestOneKeySourceServesTheSecretPlaneAndTheContentCipher(t *testing.T) {
	ctx := context.Background()
	clock := ciphertest.NewClock(t0())
	fake := ciphertest.NewFake(clock)
	scope := domain.AppScope("support")
	env, err := secrets.CipherOver(fake, clock).Encrypt(ctx, scope, "r", []byte("x"))
	require.NoError(t, err)
	sealed, err := cipher.New(fake, clock).Seal(ctx, scope, "kernel.body", []byte("y"))
	require.NoError(t, err)
	assert.Equal(t, env.KeyID, domain.KeyIDOf(scope, 1))
	p, err := domain.ParseSealed(sealed)
	require.NoError(t, err)
	assert.Equal(t, env.KeyID, p.KeyID, "one key, two seams")
}

// CipherOver on an unreachable key service is unavailable, not internal.
func TestCipherOverAnUnavailableSource(t *testing.T) {
	clock := ciphertest.NewClock(t0())
	fake := ciphertest.NewFake(clock)
	fake.SetDown(true)
	_, err := secrets.CipherOver(fake, clock).Encrypt(context.Background(), domain.AppScope("a"), "r", []byte("x"))
	assert.True(t, domain.HasCode(err, domain.CodeCipherUnavailable))
	assert.True(t, domain.IsRetryable(err))
}
