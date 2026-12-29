package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/auth/authtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

// The issue's rules, each through the HTTP edge (docs/2026-11-11-design-identity.md
// §2.1, Credential.BodySHA256): an authenticator may ask for the SHA-256 of
// the request's body, and only then is the body read.

const messagesPath = "/v1/apps/demo/sessions/s1/agents/a1/messages"

// asker asks for the body's digest and records what it was told. It claims
// the credential (an identity) or steps aside, as set.
type asker struct {
	mu      sync.Mutex
	claim   bool
	ignore  bool // keeps going whatever the digest answered (a careless authenticator)
	digests [][32]byte
	errs    []error
}

func (a *asker) Authenticate(ctx context.Context, c domain.Credential) (domain.Identity, domain.CredentialOrigin, bool, error) {
	d, err := c.BodySHA256(ctx)
	a.mu.Lock()
	a.digests = append(a.digests, d)
	a.errs = append(a.errs, err)
	a.mu.Unlock()
	if err != nil && !a.ignore {
		return domain.Identity{}, domain.CredentialOrigin{}, true, err
	}
	if !a.claim {
		return domain.Identity{}, domain.CredentialOrigin{}, false, nil
	}
	return domain.Identity{Subject: "alice", Audience: domain.AudienceEmployee,
		Scopes: []string{domain.ScopeSessionsWrite, domain.ScopeAdminRead, domain.ScopeSessionsReadAll}}, domain.CredentialOrigin{}, true, nil
}

// tripwire is a body that must never be read.
type tripwire struct{ read bool }

func (r *tripwire) Read([]byte) (int, error) {
	r.read = true
	return 0, errors.New("the body was read")
}
func (r *tripwire) Close() error { return nil }

// counted is a body that says how many bytes were read from it.
type counted struct {
	r io.Reader
	n int
}

func (c *counted) Read(p []byte) (int, error) { n, err := c.r.Read(p); c.n += n; return n, err }
func (c *counted) Close() error               { return nil }

func sendBody(h http.Handler, method, path string, body io.ReadCloser, length int64, opts ...reqOpt) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Body, req.ContentLength = body, length
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer x")
	for _, o := range opts {
		o(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func messageBody(pad int) []byte {
	return []byte(`{"kind":"user","payload":{"text":"` + strings.Repeat("a", pad) + `"}}`)
}

func bodyEnv(t *testing.T, links ...domain.Authenticator) (*env, *[][]byte) {
	t.Helper()
	e := newEnv(t)
	e.deps.Authentication = chainOf(links...)
	e.deps.Authorizer = auth.DefaultScopes()
	e.seedSession(t, "s1", grant(authtest.BodyBoundSubject, domain.ActionPost), grant("alice", domain.ActionPost))
	var got [][]byte
	e.deps.PostMessage = postFn(func(_ context.Context, c postCmd) (usecase.PostMessageResult, error) {
		got = append(got, append([]byte(nil), c.Payload...))
		return usecase.PostMessageResult{}, errors.New("stop here")
	})
	return e, &got
}

// A custom authenticator that checks a proof binding the body's SHA-256
// succeeds, and the handler still gets the whole body.
func TestAnAuthenticatorChecksAProofThatBindsTheBody(t *testing.T) {
	e, got := bodyEnv(t, authtest.BodyBoundProof{})
	body := messageBody(10)
	c := authtest.BodyBoundProof{}.ProofFor(body)
	rec := do(t, e.handler(), http.MethodPost, messagesPath, body, header("Authorization", "DPoP "+c.Token), header("DPoP", c.Proof))
	require.NotEqual(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	require.Len(t, *got, 1, "the handler ran: %s", rec.Body)
	assert.JSONEq(t, `{"text":"aaaaaaaaaa"}`, string((*got)[0]), "the handler read the whole body as before")
}

// A proof made for another body is refused: a captured proof cannot carry
// a tampered body.
func TestATamperedBodyIsRefused(t *testing.T) {
	e, got := bodyEnv(t, authtest.BodyBoundProof{})
	c := authtest.BodyBoundProof{}.ProofFor(messageBody(10))
	rec := do(t, e.handler(), http.MethodPost, messagesPath, messageBody(11), header("Authorization", "DPoP "+c.Token), header("DPoP", c.Proof))
	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	assert.Equal(t, domain.CodeUnauthenticated, decode(t, rec)["code"])
	assert.Empty(t, *got, "the handler never ran")
}

// Nothing is read unless an authenticator asks: not by the chain, not by
// the edge, whatever the route or the credential.
func TestNoBodyIsReadUnlessAnAuthenticatorAsks(t *testing.T) {
	var seen []domain.Credential
	e, _ := bodyEnv(t, recording{&seen})
	for _, path := range []string{"/v1/me", messagesPath} {
		w := &tripwire{}
		sendBody(e.handler(), http.MethodPost, path, w, 1<<10, header("Authorization", "Bearer tok"))
		assert.False(t, w.read, "%s: the body was read though no authenticator asked", path)
	}
	require.NotEmpty(t, seen)
}

// The read is bounded: a body past the route's limit (1 MiB for a JSON
// route) is refused limit.*, never cut short and hashed, whether the
// length was declared or the body is chunked. A declared length reads
// nothing.
func TestAnOversizeBodyIsRefusedNotHashed(t *testing.T) {
	a := &asker{claim: true}
	e, got := bodyEnv(t, a)

	w := &tripwire{}
	rec := sendBody(e.handler(), http.MethodPost, messagesPath, w, (1<<20)+1)
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	assert.True(t, domain.HasCode(a.errs[0], domain.CodeBodyTooLarge), "%v", a.errs[0])
	assert.Equal(t, "limit.request_body", decode(t, rec)["code"])
	assert.False(t, w.read, "a declared length past the bound reads nothing")

	rec = sendBody(e.handler(), http.MethodPost, messagesPath, io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("a"), (1<<20)+1))), -1)
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, "chunked: %s", rec.Body)
	assert.Equal(t, [32]byte{}, a.digests[1], "no digest of a cut-short body")

	// at the bound it is hashed
	at := bytes.Repeat([]byte("a"), 1<<20)
	rec = sendBody(e.handler(), http.MethodPost, messagesPath, io.NopCloser(bytes.NewReader(at)), int64(len(at)))
	require.NoError(t, a.errs[2], rec.Body.String())
	assert.Equal(t, sha256.Sum256(at), a.digests[2])
	assert.Empty(t, *got)
}

// An authenticator that ignores the refusal still never hands the handler
// a truncated body: what was read is not given back.
func TestAnIgnoredRefusalNeverGivesTheHandlerATruncatedBody(t *testing.T) {
	a := &asker{claim: true, ignore: true}
	e, got := bodyEnv(t, a)
	big := messageBody(1 << 20)
	rec := sendBody(e.handler(), http.MethodPost, messagesPath, io.NopCloser(bytes.NewReader(big)), -1)
	require.Error(t, a.errs[0])
	assert.GreaterOrEqual(t, rec.Code, 400, rec.Body.String())
	assert.Empty(t, *got, "the handler never ran on cut-short bytes")
}

// A route with a limit of its own (a build's sources, 8 MiB) is bounded by
// it, not by the node's small default.
func TestARoutesOwnLimitBoundsTheRead(t *testing.T) {
	a := &asker{claim: true}
	e, _ := bodyEnv(t, a)
	two := bytes.Repeat([]byte("a"), 2<<20)
	sendBody(e.handler(), http.MethodPost, "/v1/admin/build", io.NopCloser(bytes.NewReader(two)), int64(len(two)))
	require.NoError(t, a.errs[0], "2 MiB is within a build's 8 MiB")
	assert.Equal(t, sha256.Sum256(two), a.digests[0])

	over := bytes.Repeat([]byte("a"), (8<<20)+1)
	rec := sendBody(e.handler(), http.MethodPost, "/v1/admin/build", io.NopCloser(bytes.NewReader(over)), int64(len(over)))
	assert.True(t, domain.HasCode(a.errs[1], domain.CodeBodyTooLarge), "%v", a.errs[1])
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

// A route that streams a large body refuses a credential that asks, with a
// code of its own, and does not buffer: the body is never read.
func TestAStreamingRouteRefusesACredentialThatAsks(t *testing.T) {
	for name, path := range map[string]string{
		"session import":  "/v1/apps/demo/sessions/import",
		"artifact upload": "/v1/apps/demo/sessions/s1/artifacts",
	} {
		a := &asker{claim: true}
		e, _ := bodyEnv(t, a)
		w := &tripwire{}
		rec := sendBody(e.handler(), http.MethodPost, path, w, 1<<10)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "%s: %s", name, rec.Body)
		assert.Equal(t, domain.CodeBodyDigestUnsupported, decode(t, rec)["code"], name)
		assert.NotEmpty(t, decode(t, rec)["reason"], name)
		require.Len(t, a.errs, 1, name)
		assert.True(t, domain.HasCode(a.errs[0], domain.CodeBodyDigestUnsupported), name)
		assert.False(t, w.read, "%s: not buffered", name)
	}
}

// A second authenticator in the chain gets the same answer, the body is
// read from the wire once, and the handler reads the whole of it.
func TestTwoAuthenticatorsGetTheSameDigestAndTheBodyIsReadOnce(t *testing.T) {
	first, second := &asker{}, &asker{claim: true}
	e, got := bodyEnv(t, first, second)
	body := messageBody(100)
	src := &counted{r: bytes.NewReader(body)}
	sendBody(e.handler(), http.MethodPost, messagesPath, src, int64(len(body)))
	require.Len(t, first.digests, 1)
	require.Len(t, second.digests, 1)
	assert.Equal(t, sha256.Sum256(body), first.digests[0])
	assert.Equal(t, first.digests[0], second.digests[0], "the same answer")
	assert.Equal(t, len(body), src.n, "read from the wire once")
	require.Len(t, *got, 1)
	assert.JSONEq(t, `{"text":"`+strings.Repeat("a", 100)+`"}`, string((*got)[0]))
}

// The same authenticator asking twice is answered from the one read, and
// the answer to a refusal is the same refusal.
func TestAskingTwiceIsOneRead(t *testing.T) {
	var once domain.Authenticator = twice{}
	e, got := bodyEnv(t, once)
	body := messageBody(5)
	src := &counted{r: bytes.NewReader(body)}
	rec := sendBody(e.handler(), http.MethodPost, messagesPath, src, int64(len(body)))
	assert.Equal(t, len(body), src.n)
	require.Len(t, *got, 1, "the authenticator accepted two equal answers: %s", rec.Body)
}

type twice struct{}

func (twice) Authenticate(ctx context.Context, c domain.Credential) (domain.Identity, domain.CredentialOrigin, bool, error) {
	a, err := c.BodySHA256(ctx)
	if err != nil {
		return domain.Identity{}, domain.CredentialOrigin{}, true, err
	}
	b, err := c.BodySHA256(ctx)
	if err != nil || a != b {
		return domain.Identity{}, domain.CredentialOrigin{}, true, domain.Internal("asked twice, answered twice differently", err)
	}
	return domain.Identity{Subject: "alice", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsWrite}}, domain.CredentialOrigin{}, true, nil
}

// No body is the digest of nothing: a request with none, whatever its
// method.
func TestAnEmptyBodyIsTheDigestOfNothing(t *testing.T) {
	a := &asker{claim: true}
	e, _ := bodyEnv(t, a)
	do(t, e.handler(), http.MethodGet, "/v1/me", nil, header("Authorization", "Bearer x"))
	do(t, e.handler(), http.MethodPost, messagesPath, nil, header("Authorization", "Bearer x"))
	require.Len(t, a.digests, 2)
	for i := range a.digests {
		require.NoError(t, a.errs[i])
		assert.Equal(t, sha256.Sum256(nil), a.digests[i])
	}
}

// A request that sends no credential at all is read by nobody: the chain
// does not ask on its behalf, and the loopback and cookie rules are as they
// were (their own tests).
func TestARequestWithNoCredentialStillReadsNothingWhenNobodyAsks(t *testing.T) {
	var seen []domain.Credential
	e, _ := bodyEnv(t, recording{&seen})
	w := &tripwire{}
	req := httptest.NewRequest(http.MethodPost, messagesPath, nil)
	req.Body, req.ContentLength = w, 10
	e.handler().ServeHTTP(httptest.NewRecorder(), req)
	assert.False(t, w.read)
}

// The routes the digest's bound names are real routes.
func TestTheBodyDigestBoundsNameRealRoutes(t *testing.T) {
	routes := map[string]bool{}
	for _, r := range httpapi.Routes() {
		routes[r.Method+" "+r.Pattern] = true
	}
	for _, p := range httpapi.BodyDigestRoutes() {
		assert.True(t, routes[p], "%s is not in the route table", p)
	}
}
