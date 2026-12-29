package domain_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A credential nobody gave a body to (a test's, the CLI's) answers a clear
// unavailable error, never the digest of nothing: a proof bound to the empty
// body would otherwise hold for a request that has one.
func TestACredentialWithNoBodySourceAnswersUnavailable(t *testing.T) {
	_, err := domain.Credential{}.BodySHA256(context.Background())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeBodyUnavailable), "%v", err)
	assert.True(t, domain.HasCode(err, "unavailable"))
}

// WithBody is the in-memory source: the digest of the bytes as given, and
// no body is the digest of nothing.
func TestWithBodyAnswersTheDigestOfTheBytes(t *testing.T) {
	ctx := context.Background()
	raw := []byte(`{"a": 1}`) // not canonical on purpose: the bytes as they arrived
	got, err := domain.Credential{}.WithBody(raw).BodySHA256(ctx)
	require.NoError(t, err)
	assert.Equal(t, sha256.Sum256(raw), got)

	got, err = domain.Credential{}.WithBody(nil).BodySHA256(ctx)
	require.NoError(t, err)
	assert.Equal(t, sha256.Sum256(nil), got, "no body is the digest of nothing")
	assert.Equal(t, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", hexOf(got))
}

// The source travels with the credential's copies (the edge hands an
// authenticator a copy), is cleared by a nil source, and a done context is
// refused as unavailable before the source is asked.
func TestABodySourceTravelsWithTheCredentialAndHonoursTheContext(t *testing.T) {
	asked := 0
	src := func(context.Context) ([32]byte, error) { asked++; return sha256.Sum256([]byte("x")), nil }
	c := domain.Credential{Method: "POST"}.WithBodySHA256(src)
	cp := c
	cp.Cookies = nil
	_, err := cp.BodySHA256(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, asked)

	_, err = c.WithBodySHA256(nil).BodySHA256(context.Background())
	assert.True(t, domain.HasCode(err, domain.CodeBodyUnavailable))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = c.BodySHA256(ctx)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	assert.Equal(t, 1, asked, "a done context reads nothing")
}

// A source's failure comes back as it is, so the edge's refusals keep their codes.
func TestABodySourcesErrorIsReturnedAsIs(t *testing.T) {
	want := domain.New(domain.CodeBodyTooLarge, "too big")
	_, err := domain.Credential{}.WithBodySHA256(func(context.Context) ([32]byte, error) { return [32]byte{}, want }).BodySHA256(context.Background())
	assert.True(t, errors.Is(err, want))
	assert.True(t, domain.HasCode(err, "limit"))
}

func hexOf(d [32]byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 64)
	for _, b := range d {
		out = append(out, digits[b>>4], digits[b&15])
	}
	return string(out)
}
