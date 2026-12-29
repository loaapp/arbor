package authtest

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// BoundProof is the reference of an authenticator that binds a proof to the
// request (docs/2026-11-11-design-identity.md §12): it handles the dpop
// scheme, and the proof header is "<method> <url>", a stand-in for the
// htm and htu claims of an RFC 9449 proof's signed payload. It accepts the
// proof only for the request's own method (exactly) and URL (domain.SameHTU,
// never an empty one), and refuses any other as auth.unauthenticated. A real
// key-bound authenticator checks the proof's signature and the token's key
// thumbprint as well; this one proves the credential carries what the
// binding needs.
type BoundProof struct{}

// BoundProofSubject is the subject BoundProof answers.
const BoundProofSubject = "bound-subject"

// ProofFor is the credential a client sends for a request of method to url:
// a proof made for that request.
func (BoundProof) ProofFor(method, url string) domain.Credential {
	return domain.Credential{Scheme: "dpop", Token: "bound-token", Proof: method + " " + url}
}

// Authenticate implements domain.Authenticator.
func (BoundProof) Authenticate(ctx context.Context, c domain.Credential) (domain.Identity, domain.CredentialOrigin, bool, error) {
	none := domain.CredentialOrigin{}
	if err := ctx.Err(); err != nil {
		return domain.Identity{}, none, true, domain.Unavailable("context done", err)
	}
	_, from, ok := c.Pick(func(scheme string) bool { return scheme == "dpop" })
	if !ok {
		return domain.Identity{}, none, false, nil
	}
	htm, htu, ok := strings.Cut(c.Proof, " ")
	if !ok || htm == "" || htm != c.Method || !domain.SameHTU(htu, c.URL) {
		return domain.Identity{}, none, true, domain.Unauthenticated("proof not made for this request")
	}
	return domain.Identity{Subject: BoundProofSubject, Audience: domain.AudienceCustomer}, from, true, nil
}

// RunRequestBinding is the contract of an authenticator that checks a
// proof against the request's method and URL, as the edge carries them in
// the Credential. proofFor makes the credential a client would send for a
// request of that method and URL (a proof bound to them), with the
// Credential's Method and URL left for the case to fill as the edge does.
// It accepts its own request and refuses, as auth.unauthenticated, the same
// proof on another method, another path, another host, another scheme and
// on a Credential that carries no URL (a node with no public origin).
func RunRequestBinding(t *testing.T, a domain.Authenticator, proofFor func(method, url string) domain.Credential) {
	const own = "https://node.example/v1/sessions"
	at := func(method, url string) domain.Credential {
		c := proofFor("POST", own) // always the proof made for the own request
		c.Method, c.URL = method, url
		return c
	}
	ctx := context.Background()

	_, _, ok, err := a.Authenticate(ctx, at("POST", own))
	require.NoError(t, err, "its own method and URL")
	assert.True(t, ok)
	_, _, ok, err = a.Authenticate(ctx, at("POST", "https://NODE.example:443/v1/sessions"))
	require.NoError(t, err, "the same URL, written another way")
	assert.True(t, ok)

	for name, c := range map[string]domain.Credential{
		"another method": at("GET", own),
		"another path":   at("POST", "https://node.example/v1/other"),
		"another host":   at("POST", "https://other.example/v1/sessions"),
		"another scheme": at("POST", "http://node.example/v1/sessions"),
		"another port":   at("POST", "https://node.example:8443/v1/sessions"),
		"no URL":         at("POST", ""),
		"no method":      at("", own),
		"no proof": func() domain.Credential {
			c := at("POST", own)
			c.Proof = ""
			return c
		}(),
	} {
		id, _, ok, err := a.Authenticate(ctx, c)
		require.Error(t, err, name)
		assert.True(t, ok, "%s: a recognized credential that fails is handled", name)
		assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "%s: %v", name, err)
		assert.Equal(t, domain.Identity{}, id, name)
	}
}
