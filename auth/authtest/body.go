package authtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// BodyBoundProof is the reference of an authenticator whose proof binds the
// request's body (docs/2026-11-11-design-identity.md §2.1): it handles the dpop scheme, and
// the proof header is the hex SHA-256 of the body, a stand-in for the claim
// of an RFC 9449-style proof's signed payload that holds the body's digest.
// It asks the credential for the digest (Credential.BodySHA256) and accepts
// the proof only for that body, refusing any other as auth.unauthenticated;
// an error from the digest (a body past the bound, a route that streams its
// body) is returned as it is. A real implementation checks the proof's
// signature and the token's key as well.
type BodyBoundProof struct{}

// BodyBoundSubject is the subject BodyBoundProof answers.
const BodyBoundSubject = "body-bound-subject"

// ProofFor is the credential a client sends for a request with body: a proof
// made for those bytes. Method, URL and the body's source are left for the
// case to fill as the edge does.
func (BodyBoundProof) ProofFor(body []byte) domain.Credential {
	d := sha256.Sum256(body)
	return domain.Credential{Scheme: "dpop", Token: "body-bound-token", Proof: hex.EncodeToString(d[:])}
}

// Authenticate implements domain.Authenticator.
func (BodyBoundProof) Authenticate(ctx context.Context, c domain.Credential) (domain.Identity, domain.CredentialOrigin, bool, error) {
	none := domain.CredentialOrigin{}
	if err := ctx.Err(); err != nil {
		return domain.Identity{}, none, true, domain.Unavailable("context done", err)
	}
	_, from, ok := c.Pick(func(scheme string) bool { return scheme == "dpop" })
	if !ok {
		return domain.Identity{}, none, false, nil
	}
	d, err := c.BodySHA256(ctx)
	if err != nil {
		return domain.Identity{}, none, true, err
	}
	if c.Proof != hex.EncodeToString(d[:]) {
		return domain.Identity{}, none, true, domain.Unauthenticated("proof not made for this body")
	}
	return domain.Identity{Subject: BodyBoundSubject, Audience: domain.AudienceCustomer}, from, true, nil
}

// RunBodyBinding is the contract of an authenticator that checks a proof
// against the SHA-256 of the request's body, as the credential gives it
// (Credential.BodySHA256). proofFor makes the credential a client would send
// for a request with that body (a proof bound to it). It accepts its own
// body (including no body, the digest of nothing); refuses, as
// auth.unauthenticated, the same proof on another body, on a body with one
// byte changed, and on none; hands back unchanged the error the digest
// answers (a body past the bound, a route that streams: the edge's refusal
// is not its own to rename); and refuses, never accepts, a credential no edge
// built, which cannot say what the body was.
func RunBodyBinding(t *testing.T, a domain.Authenticator, proofFor func(body []byte) domain.Credential) {
	ctx := context.Background()
	own := []byte(`{"amount": 10,  "to":"bob"}`) // not canonical on purpose: the bytes as they arrived
	with := func(proofOf, sent []byte) domain.Credential { return proofFor(proofOf).WithBody(sent) }

	for name, body := range map[string][]byte{"its own body": own, "no body": nil, "an empty body": {}} {
		_, _, ok, err := a.Authenticate(ctx, with(body, body))
		require.NoError(t, err, name)
		assert.True(t, ok, name)
	}

	tampered := append([]byte(nil), own...)
	tampered[len(tampered)-3] = 'c'
	for name, c := range map[string]domain.Credential{
		"another body":           with(own, []byte(`{"amount": 99}`)),
		"one byte changed":       with(own, tampered),
		"a body sent with none":  with(nil, own),
		"no body for a proof":    with(own, nil),
		"decoded, not as it was": with(own, []byte(`{"amount":10,"to":"bob"}`)),
	} {
		id, _, ok, err := a.Authenticate(ctx, c)
		require.Error(t, err, name)
		assert.True(t, ok, "%s: a recognized credential that fails is handled", name)
		assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "%s: %v", name, err)
		assert.Equal(t, domain.Identity{}, id, name)
	}

	for _, refusal := range []*domain.Error{
		domain.New(domain.CodeBodyTooLarge, "too large"),
		domain.New(domain.CodeBodyDigestUnsupported, "streams"),
	} {
		c := proofFor(own).WithBodySHA256(func(context.Context) ([32]byte, error) { return [32]byte{}, refusal })
		id, _, ok, err := a.Authenticate(ctx, c)
		assert.True(t, ok, refusal.Code)
		assert.True(t, domain.HasCode(err, refusal.Code), "%s: %v", refusal.Code, err)
		assert.Equal(t, domain.Identity{}, id, refusal.Code)
	}

	id, _, ok, err := a.Authenticate(ctx, proofFor(own)) // no source: not an edge's credential
	assert.True(t, ok)
	assert.True(t, domain.HasCode(err, domain.CodeBodyUnavailable), "%v", err)
	assert.Equal(t, domain.Identity{}, id)

	// the body is asked for only by a credential this authenticator handles
	called := false
	other := domain.Credential{Scheme: "x-other", Token: "t"}.WithBodySHA256(func(context.Context) ([32]byte, error) { called = true; return [32]byte{}, nil })
	_, _, ok, err = a.Authenticate(ctx, other)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.False(t, called, "a credential that is not its own is not worth a read")
}
