package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/auth/authtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// recording records the credentials that reach it and steps aside.
type recording struct{ seen *[]domain.Credential }

func (r recording) Authenticate(_ context.Context, c domain.Credential) (domain.Identity, domain.CredentialOrigin, bool, error) {
	*r.seen = append(*r.seen, c.WithBodySHA256(nil)) // the edge's body source is a function; a test compares the rest
	return domain.Identity{}, domain.CredentialOrigin{}, false, nil
}

func chainOf(links ...domain.Authenticator) httpapi.Authentication {
	return auth.Delegation{Next: auth.Chain{Links: links}}
}

// A header that is not "<scheme> <token>" is the edge's to refuse: 401
// before any authenticator runs.
func TestAMalformedAuthorizationHeaderIs401BeforeAnyAuthenticator(t *testing.T) {
	for _, h := range []string{"Bearer", "Bearer ", "garbage", " token", "Bearer  "} {
		e := newEnv(t)
		var seen []domain.Credential
		e.deps.Authentication = chainOf(recording{&seen})
		rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, header("Authorization", h))
		require.Equal(t, http.StatusUnauthorized, rec.Code, "%q: %s", h, rec.Body)
		assert.Equal(t, domain.CodeUnauthenticated, decode(t, rec)["code"], h)
		assert.Empty(t, seen, "%q: no authenticator ran", h)
	}
}

// A credential presented under a scheme no authenticator handles is 401,
// never anonymous: a caller never loses its credential silently.
func TestADPoPCredentialNoAuthenticatorHandlesIs401(t *testing.T) {
	e := newEnv(t)
	e.deps.Authentication = chainOf(auth.Builtin(auth.Local{Token: "s3cret", TrustLoopback: true}), auth.Builtin(auth.None{}))
	rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, header("Authorization", "DPoP eyJ.a.b"), header("DPoP", "eyJ.proof.c"))
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	body := decode(t, rec)
	assert.Equal(t, domain.CodeUnauthenticated, body["code"])
	assert.Equal(t, "credential scheme not accepted", body["reason"])

	rec = do(t, e.handler(), http.MethodGet, "/v1/me", nil)
	assert.Equal(t, http.StatusOK, rec.Code, "no credential at all is anonymous, as before: %s", rec.Body)
	assert.Equal(t, "anonymous", decode(t, rec)["subject"])
}

// The edge builds the credential once: the scheme lower-cased, the token
// and the DPoP proof as sent, and Local only for a loopback request that
// carries no forwarding header, is not cross-site and was sent to a loopback
// Host (loopback_trust_test.go); the delegation header is its own argument.
func TestTheEdgeBuildsTheCredential(t *testing.T) {
	e := newEnv(t)
	var seen []domain.Credential
	e.deps.Authentication = chainOf(recording{&seen})
	h := e.handler()
	remote := func(addr string) reqOpt {
		return func(r *http.Request) { r.RemoteAddr = addr; r.Host = "localhost:8787" }
	}

	do(t, h, http.MethodGet, "/v1/me", nil, header("Authorization", "DPoP  tok-1 "), header("DPoP", "proof-1"), remote("10.0.0.7:1"))
	do(t, h, http.MethodGet, "/v1/me", nil, remote("127.0.0.1:5000"))
	do(t, h, http.MethodGet, "/v1/me", nil, remote("[::1]:5000"))
	do(t, h, http.MethodGet, "/v1/me", nil, remote("127.0.0.1:5000"), header("X-Forwarded-For", "10.0.0.7"))
	do(t, h, http.MethodGet, "/v1/me", nil, remote("127.0.0.1:5000"), header("Forwarded", "for=10.0.0.7"))
	do(t, h, http.MethodGet, "/v1/me", nil, remote("10.0.0.7:5000"))
	assert.Equal(t, []domain.Credential{
		{Scheme: "dpop", Token: "tok-1", Proof: "proof-1", Method: "GET"},
		{Local: true, Method: "GET"},
		{Local: true, Method: "GET"},
		{Method: "GET"},
		{Method: "GET"},
		{Method: "GET"},
	}, seen, "no public origin: no URL")

	assert.Equal(t, auth.HeaderOnBehalfOf, httpapi.HeaderOnBehalfOf, "one header, read at the edge, named in delegation's refusals")
}

// The credential's URL is the request's target at the node's public origin
// (--public-url), as RFC 9449 §4.3 compares htu: scheme, host and path, no
// query, no fragment. A caller's Host header and X-Forwarded-* headers are
// never read into it, the method is the request's own, and a path prefix
// on the public URL is not added (the API lives at the root).
func TestTheEdgeBuildsTheCredentialsURLFromThePublicOrigin(t *testing.T) {
	e := newEnv(t)
	e.deps.PublicURL = "https://Node.Example:443/"
	var seen []domain.Credential
	e.deps.Authentication = chainOf(recording{&seen})
	h := e.handler()

	do(t, h, http.MethodGet, "/v1/me?a=b&c=d#frag", nil, header("Authorization", "DPoP tok"), header("DPoP", "p"))
	do(t, h, http.MethodGet, "/v1/me", nil,
		func(r *http.Request) { r.Host = "evil.example" },
		header("X-Forwarded-Host", "evil.example"), header("X-Forwarded-Proto", "http"),
		header("X-Forwarded-Port", "81"), header("Forwarded", "host=evil.example;proto=http"))
	require.Len(t, seen, 2)
	assert.Equal(t, "GET", seen[0].Method)
	assert.Equal(t, "https://node.example/v1/me", seen[0].URL)
	assert.True(t, domain.SameHTU("https://node.example:443/v1/me?x=1", seen[0].URL))
	assert.Equal(t, "GET", seen[1].Method)
	assert.Equal(t, "https://node.example/v1/me", seen[1].URL, "hostile Host and forwarding headers never reach it")

	e = newEnv(t)
	e.deps.PublicURL = "http://localhost:8787/base/"
	seen = nil
	e.deps.Authentication = chainOf(recording{&seen})
	do(t, e.handler(), http.MethodGet, "/v1/me", nil)
	require.Len(t, seen, 1)
	assert.Equal(t, "http://localhost:8787/v1/me", seen[0].URL, "a port that is not the default stays; a path prefix on the public URL is dropped")
}

// A node with no usable public origin leaves the URL empty, whatever the
// request's Host says: an authenticator that binds a proof to the URL
// then refuses, and nothing falls back to the Host header.
func TestTheEdgeLeavesTheCredentialsURLEmptyWithoutAPublicOrigin(t *testing.T) {
	for _, public := range []string{"", "node.example", "/v1", "ftp://node.example", "https://u:p@node.example"} {
		e := newEnv(t)
		e.deps.PublicURL = public
		var seen []domain.Credential
		e.deps.Authentication = chainOf(recording{&seen})
		do(t, e.handler(), http.MethodGet, "/v1/me", nil, func(r *http.Request) { r.Host = "evil.example" }, header("X-Forwarded-Host", "evil.example"))
		require.Len(t, seen, 1, public)
		assert.Equal(t, "GET", seen[0].Method, public)
		assert.Empty(t, seen[0].URL, "public URL %q", public)
	}
}

// Through the edge, a proof bound to a request holds for that request alone
// (the contract suite's reference authenticator): the same proof is
// refused on another path, whatever the Host header says, and is refused
// everywhere on a node with no public origin.
func TestAProofBoundToARequestIsCheckedAgainstThePublicOrigin(t *testing.T) {
	var b authtest.BoundProof
	send := func(e *env, path, proofFor string, opts ...reqOpt) *httptest.ResponseRecorder {
		c := b.ProofFor("GET", "https://node.example"+proofFor)
		return do(t, e.handler(), http.MethodGet, path, nil, append([]reqOpt{header("Authorization", "DPoP "+c.Token), header("DPoP", c.Proof)}, opts...)...)
	}
	e := newEnv(t)
	e.deps.PublicURL = "https://node.example"
	e.deps.Authentication = chainOf(b)
	e.deps.Authorizer = auth.DefaultScopes()

	rec := send(e, "/v1/me?x=1", "/v1/me")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, authtest.BoundProofSubject, decode(t, rec)["subject"])

	rec = send(e, "/v1/me", "/v1/me", func(r *http.Request) { r.Host = "evil.example" }, header("X-Forwarded-Host", "evil.example"))
	assert.Equal(t, http.StatusOK, rec.Code, "the Host header is not the URL: "+rec.Body.String())

	rec = send(e, "/v1/sessions", "/v1/me")
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "the proof made for /v1/me, replayed on another route")
	assert.Equal(t, "proof not made for this request", decode(t, rec)["reason"])

	e = newEnv(t)
	e.deps.Authentication = chainOf(b)
	e.deps.Authorizer = auth.DefaultScopes()
	rec = send(e, "/v1/me", "/v1/me", func(r *http.Request) { r.Host = "node.example" })
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "no public origin: nothing to bind the proof to, and no fallback to Host")
}
