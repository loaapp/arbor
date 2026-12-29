package cipher_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
)

func t0() time.Time { return time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC) }

// harness is the built-in cipher over the in-memory key source.
func harness(*testing.T) ciphertest.Harness {
	clock := ciphertest.NewClock(t0())
	fake := ciphertest.NewFake(clock)
	return ciphertest.Harness{
		Cipher:  cipher.New(fake, clock),
		Source:  fake,
		Advance: clock.Advance,
		Calls:   fake.Calls,
		SetDown: fake.SetDown,
	}
}

// The built-in cipher over Fake passes the contract every content cipher
// and key source passes.
func TestTheBuiltInCipherPassesTheSuite(t *testing.T) { ciphertest.Run(t, harness) }

// Fake alone is a key source the suite holds to its half.
func TestFakePassesTheKeySourceSuite(t *testing.T) {
	ciphertest.Run(t, func(*testing.T) ciphertest.Harness {
		clock := ciphertest.NewClock(t0())
		f := ciphertest.NewFake(clock)
		return ciphertest.Harness{Source: f, Advance: clock.Advance, Calls: f.Calls, SetDown: f.SetDown}
	})
}

// A key that is cached until its Expires is asked for again after it,
// which is how a destroy on another node reaches this one.
func TestAKeyIsAskedForAgainAfterItsExpiry(t *testing.T) {
	ctx := context.Background()
	clock := ciphertest.NewClock(t0())
	fake := ciphertest.NewFake(clock)
	c := cipher.New(fake, clock)
	scope := domain.PartitionScope("app", "p")
	sealed, err := c.Seal(ctx, scope, "kernel.body", []byte("x"))
	require.NoError(t, err)
	_, err = c.Open(ctx, scope, "kernel.body", sealed)
	require.NoError(t, err)

	// destroyed behind the cipher's back (another node): opens until the key expires
	require.NoError(t, fake.Destroy(ctx, scope))
	_, err = c.Open(ctx, scope, "kernel.body", sealed)
	require.NoError(t, err)
	clock.Advance(ciphertest.DefaultTTL + time.Second)
	_, err = c.Open(ctx, scope, "kernel.body", sealed)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "%v", err)
}

// A key source that fails with an error that is not a domain error is the
// key service unavailable, retryable.
type brokenSource struct{ domain.KeySource }

func (brokenSource) DataKey(context.Context, domain.ScopeKey, int) (domain.DataKey, error) {
	return domain.DataKey{}, errors.New("connection reset")
}

func TestAnUnclassifiedSourceErrorIsUnavailable(t *testing.T) {
	c := cipher.New(brokenSource{}, ciphertest.NewClock(t0()))
	_, err := c.Seal(context.Background(), domain.AppScope("a"), "kernel.body", []byte("x"))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCipherUnavailable))
	assert.True(t, domain.IsRetryable(err))
}

type deadReader struct{}

func (deadReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

func TestNoEntropyIsInternalNeverASealWithAZeroNonce(t *testing.T) {
	clock := ciphertest.NewClock(t0())
	c := cipher.New(ciphertest.NewFake(clock), clock)
	c.Entropy = deadReader{}
	_, err := c.Seal(context.Background(), domain.AppScope("a"), "kernel.body", []byte("x"))
	assert.True(t, domain.HasCode(err, "internal"), "%v", err)
}

func TestAnEmptyClassIsRefused(t *testing.T) {
	clock := ciphertest.NewClock(t0())
	c := cipher.New(ciphertest.NewFake(clock), clock)
	_, err := c.Seal(context.Background(), domain.AppScope("a"), "", []byte("x"))
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// The segment size is a stream's own (its header carries it), so a node
// that changes its setting still opens what it sealed.
func TestAStreamCarriesItsSegmentSize(t *testing.T) {
	ctx := context.Background()
	clock := ciphertest.NewClock(t0())
	fake := ciphertest.NewFake(clock)
	small := cipher.New(fake, clock)
	small.SegmentSize = 1000
	scope := domain.AppScope("a")
	pt := bytes.Repeat([]byte("0123456789"), 777)
	var buf bytes.Buffer
	require.NoError(t, small.SealStream(ctx, scope, "artifact.blob", "r", bytes.NewReader(pt), &buf))

	normal := cipher.New(fake, clock)
	r, err := normal.OpenAt(ctx, scope, "artifact.blob", "r", bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)
	got := make([]byte, r.Size())
	_, err = r.ReadAt(got, 0)
	require.True(t, err == nil || err == io.EOF)
	assert.Equal(t, pt, got)
	// a range read opens one segment: a ranged read of the middle
	mid := make([]byte, 50)
	_, err = r.ReadAt(mid, 3990)
	require.NoError(t, err)
	assert.Equal(t, pt[3990:4040], mid)
}

// A blob whose sealed bytes were never sealed is not mistaken for one.
func TestAPlainBlobIsNotASealedOne(t *testing.T) {
	clock := ciphertest.NewClock(t0())
	c := cipher.New(ciphertest.NewFake(clock), clock)
	plain := bytes.Repeat([]byte("a plain document "), 20)
	_, err := c.OpenAt(context.Background(), domain.AppScope("a"), "artifact.blob", "r", bytes.NewReader(plain), int64(len(plain)))
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
}

// The keyed digest is HMAC-SHA-256 under the scope's digest key (its own
// lineage, D15): pinned against an independent computation so the
// construction cannot drift silently.
func TestTheDigestIsHMACUnderTheDigestKey(t *testing.T) {
	ctx := context.Background()
	clock := ciphertest.NewClock(t0())
	fake := ciphertest.NewFake(clock)
	c := cipher.New(fake, clock)
	scope := domain.PartitionScope("a", "p")
	got, err := c.Digest(ctx, scope, []byte("doc")) // makes the scope's key
	require.NoError(t, err)
	dk, err := fake.DigestKey(ctx, scope, 0)
	require.NoError(t, err)
	assert.Equal(t, ciphertest.HMACHex(dk.Key, []byte("doc")), got)
	// a replacement of the digest key moves the digest (the recrypt
	// command's full re-hash; nothing else does)
	_, err = fake.ReplaceDigestKey(ctx, scope)
	require.NoError(t, err)
	clock.Advance(time.Hour)
	moved, err := c.Digest(ctx, scope, []byte("doc"))
	require.NoError(t, err)
	assert.NotEqual(t, got, moved)
}

// noExpiry is a key source whose digest keys carry no Expires.
type noExpiry struct{ *ciphertest.Fake }

func (n noExpiry) DigestKey(ctx context.Context, s domain.ScopeKey, g int) (domain.DigestKey, error) {
	dk, err := n.Fake.DigestKey(ctx, s, g)
	dk.Expires = time.Time{}
	return dk, err
}

// KeyTTL bounds a key whose source gave no expiry, so a node's
// --content-key-ttl decides how long such a key sits in its memory.
func TestKeyTTLBoundsAKeyWithNoExpiry(t *testing.T) {
	ctx := context.Background()
	clock := ciphertest.NewClock(t0())
	fake := ciphertest.NewFake(clock)
	c := cipher.New(noExpiry{fake}, clock)
	c.KeyTTL = 10 * time.Second
	scope := domain.PartitionScope("app", "p")
	_, err := c.Digest(ctx, scope, []byte("x"))
	require.NoError(t, err)
	_, err = c.Digest(ctx, scope, []byte("y"))
	require.NoError(t, err)
	before := fake.CallsOf("DigestKey")
	clock.Advance(11 * time.Second)
	_, err = c.Digest(ctx, scope, []byte("z"))
	require.NoError(t, err)
	assert.Greater(t, fake.CallsOf("DigestKey"), before, "the digest key is asked for again past the TTL")
}

// With StaleOK a key held past its time still opens while the key service
// is unreachable; without it the value does not open; and a key the source
// says is gone is never served stale.
func TestAStaleKeyServesOnlyWhileTheSourceIsUnavailable(t *testing.T) {
	ctx := context.Background()
	scope := domain.PartitionScope("app", "p")
	for _, stale := range []bool{false, true} {
		clock := ciphertest.NewClock(t0())
		fake := ciphertest.NewFake(clock)
		c := cipher.New(fake, clock)
		c.StaleOK = stale
		sealed, err := c.Seal(ctx, scope, "kernel.body", []byte("x"))
		require.NoError(t, err)
		clock.Advance(ciphertest.DefaultTTL + time.Minute)
		fake.SetDown(true)
		got, err := c.Open(ctx, scope, "kernel.body", sealed)
		if stale {
			require.NoError(t, err)
			assert.Equal(t, "x", string(got))
			_, err = c.Seal(ctx, scope, "kernel.body", []byte("y"))
			require.NoError(t, err, "a seal rides it out too")
		} else {
			assert.True(t, domain.HasCode(err, domain.CodeCipherUnavailable), "%v", err)
		}
		fake.SetDown(false)
		require.NoError(t, fake.Destroy(ctx, scope))
		_, err = c.Open(ctx, scope, "kernel.body", sealed)
		assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "stale=%v: a destroyed key is gone, not stale: %v", stale, err)
	}
}
