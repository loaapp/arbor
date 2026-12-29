package domain_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestASealedTextNamesItsKeyAndParsesBack(t *testing.T) {
	s := domain.Sealed{Alg: domain.AlgGCM, KeyID: domain.KeyIDOf(domain.PartitionScope("support", "acme.co"), 3),
		Data: []byte{0, 1, 2, 250, 251, 252}}
	text := s.String()
	assert.True(t, strings.HasPrefix(text, "enc1.g."))
	assert.Equal(t, 4, len(strings.Split(text, ".")), "no dot but the separators, even for a dotted partition: %s", text)
	assert.True(t, domain.IsSealed(text))

	p, err := domain.ParseSealed(text)
	require.NoError(t, err)
	assert.Equal(t, domain.AlgGCM, p.Alg)
	assert.Equal(t, domain.PartitionScope("support", "acme.co"), p.Scope)
	assert.Equal(t, 3, p.Version)
	assert.Equal(t, s.Data, p.Data)
	assert.Equal(t, text, p.String())
}

func TestTheSealedParserRefusesWhatIsNotSealed(t *testing.T) {
	for text, want := range map[string]string{
		"hello":                         domain.CodeContentUnsealed,
		"":                              domain.CodeContentUnsealed,
		"enc2.g.app%2Fx%23v1.AAAA":      domain.CodeContentUnsealed,
		"enc1.g.app%2Fx%23v1":           domain.CodeContentFormat,
		"enc1..app%2Fx%23v1.AAAA":       domain.CodeContentFormat,
		"enc1.g.app%2Fx.AAAA":           domain.CodeContentFormat,
		"enc1.g.app%2Fx%23v0.AAAA":      domain.CodeContentFormat,
		"enc1.g.app%2Fx%23v1.***":       domain.CodeContentFormat,
		"enc1.g.app%2F%23v1%.AAAA":      domain.CodeContentFormat,
		"enc1.g.app%2Fx%23v1.AAAA.more": domain.CodeContentFormat,
		"enc1.g.nope%23v1.AAAA":         domain.CodeContentFormat,
	} {
		_, err := domain.ParseSealed(text)
		require.Error(t, err, text)
		assert.True(t, domain.HasCode(err, want), "%q: want %s, got %v", text, want, err)
	}
}

func TestAKeyIDRoundTrips(t *testing.T) {
	id := domain.KeyIDOf(domain.AppScope("support"), 12)
	assert.Equal(t, "app/support#v12", id)
	scope, v, ok := domain.ParseKeyID(id)
	assert.True(t, ok)
	assert.Equal(t, domain.AppScope("support"), scope)
	assert.Equal(t, 12, v)
	for _, bad := range []string{"", "app/x", "app/x#v", "app/x#v0", "nope#v1", "#v1"} {
		_, _, ok := domain.ParseKeyID(bad)
		assert.False(t, ok, bad)
	}
}

// A session's content is sealed under its partition, else its app; an
// import under its origin's partition, so destroying that key shreds it.
func TestContentScopeOfASession(t *testing.T) {
	assert.Equal(t, domain.PartitionScope("support", "acme"), domain.ContentScope(domain.Session{App: "support", Partition: "acme"}))
	assert.Equal(t, domain.AppScope("support"), domain.ContentScope(domain.Session{App: "support"}))
	assert.Equal(t, domain.PartitionScope("origin", "p1"),
		domain.ContentScope(domain.Session{App: "support", Partition: "acme", OriginApp: "origin", OriginPartition: "p1"}))
	assert.Equal(t, domain.AppScope("origin"),
		domain.ContentScope(domain.Session{App: "support", Partition: "acme", OriginApp: "origin"}))
}

func TestThePlainDigesterIsSHA256(t *testing.T) {
	got, err := domain.PlainDigester{}.Digest(context.Background(), domain.AppScope("a"), []byte("abc"))
	require.NoError(t, err)
	sum := sha256.Sum256([]byte("abc"))
	assert.Equal(t, hex.EncodeToString(sum[:]), got)
	other, _ := domain.PlainDigester{}.Digest(context.Background(), domain.AppScope("b"), []byte("abc"))
	assert.Equal(t, got, other, "unkeyed: no scope in it")
	done, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = domain.PlainDigester{}.Digest(done, domain.AppScope("a"), nil)
	assert.True(t, domain.HasCode(err, "unavailable"))
}

// RFC 5869, appendix A, test case 1: the key derivation is HKDF-SHA-256.
func TestDeriveKeyIsRFC5869(t *testing.T) {
	h := func(s string) []byte { b, err := hex.DecodeString(s); require.NoError(t, err); return b }
	ikm := h("0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b")
	salt := h("000102030405060708090a0b0c")
	info := string(h("f0f1f2f3f4f5f6f7f8f9"))
	got, err := domain.DeriveKeyN(ikm, salt, info, 42)
	require.NoError(t, err)
	assert.Equal(t, h("3cb25f25faacd57a90434f64d0362f2a2d2d0a90cf1a5a4c5db02d56ecc4c5bf34007208d5b887185865"), got)

	k, err := domain.DeriveKey(ikm, salt, info)
	require.NoError(t, err)
	assert.Equal(t, got[:32], k)
}
