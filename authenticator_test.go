package arbor_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
)

// An authenticator a composer adds runs after users and before the rest of
// the chain Config.Auth names, is advertised as custom, and may not
// produce the reserved service audience, which only the node's own
// authenticators answer (docs/2026-11-11-design-identity.md §2.2 point 3, §2.5).
func TestAnAddedAuthenticatorJoinsTheChainAndMayNotMintTheService(t *testing.T) {
	outside := auth.NewStatic(map[string]domain.Identity{
		"outside-ana": {Subject: "ana", Audience: "player"},
		"outside-svc": {Subject: "house", Audience: domain.AudienceService},
	})
	a, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Auth: "local,jwt,users", Secret: "s", NodeID: "n", Behavior: "echo"},
		arbor.WithAuthenticator(outside))
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Stores.Close(context.Background()) })
	srv := httptest.NewServer(a.Handler)
	defer srv.Close()

	status, body := call(t, http.MethodGet, srv.URL+"/v1/capabilities", "", "")
	require.Equal(t, http.StatusOK, status)
	chain := body["auth"].(map[string]any)
	assert.Equal(t, []any{"users", "custom", "local", "jwt"}, chain["chain"])
	assert.Equal(t, []any{"local", "custom", "none"}, chain["tiers"])

	status, body = call(t, http.MethodGet, srv.URL+"/v1/me", "outside-ana", "")
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, "ana", body["subject"])

	status, body = call(t, http.MethodGet, srv.URL+"/v1/me", "outside-svc", "")
	assert.Equal(t, http.StatusInternalServerError, status, body)
	assert.Equal(t, "internal.authenticator", body["code"])

	// the node's own issuer still answers the service audience
	tok, err := a.Issuer.MintUserToken(context.Background(), "builder", domain.AudienceService, nil, time.Hour)
	require.NoError(t, err)
	status, body = call(t, http.MethodGet, srv.URL+"/v1/me", tok, "")
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, "service", body["audience"])
}

// --auth custom is the chain of the authenticators added in code and
// nothing of the node's own: no jwt, no local, no users. A node's own token
// is then a credential nobody handles (401), the added one is handled, and
// a request with no credential is anonymous. custom beside the others
// changes nothing but the order they are named in.
func TestAuthCustomIsTheAddedAuthenticatorsAlone(t *testing.T) {
	outside := auth.NewStatic(map[string]domain.Identity{"outside-ana": {Subject: "ana", Audience: "player"}})
	a, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Auth: "custom", Secret: "s", NodeID: "n", Behavior: "echo"},
		arbor.WithAuthenticator(outside))
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Stores.Close(context.Background()) })
	srv := httptest.NewServer(a.Handler)
	defer srv.Close()

	status, body := call(t, http.MethodGet, srv.URL+"/v1/capabilities", "", "")
	require.Equal(t, http.StatusOK, status)
	chain := body["auth"].(map[string]any)
	assert.Equal(t, []any{"custom"}, chain["chain"])
	assert.Equal(t, []any{"custom"}, chain["tiers"])

	status, body = call(t, http.MethodGet, srv.URL+"/v1/me", "outside-ana", "")
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, "ana", body["subject"])

	own, err := a.Issuer.MintUserToken(context.Background(), "builder", domain.AudienceService, nil, time.Hour)
	require.NoError(t, err)
	status, body = call(t, http.MethodGet, srv.URL+"/v1/me", own, "")
	assert.Equal(t, http.StatusUnauthorized, status, "the node's own token: no jwt in this chain: %v", body)

	status, body = call(t, http.MethodGet, srv.URL+"/v1/me", "", "")
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, "anonymous", body["subject"])

	// beside the others it is the added authenticators' place, once
	b, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Auth: "custom,jwt", Secret: "s", NodeID: "n2", Behavior: "echo"},
		arbor.WithAuthenticator(outside))
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Stores.Close(context.Background()) })
	srv2 := httptest.NewServer(b.Handler)
	defer srv2.Close()
	_, body = call(t, http.MethodGet, srv2.URL+"/v1/capabilities", "", "")
	assert.Equal(t, []any{"custom", "jwt"}, body["auth"].(map[string]any)["chain"])
}

// An empty chain is an error, never the default: "--auth ," or " , " names
// no authenticator, which is a typo, not a request for jwt (an unset
// --auth is the default). Only custom, users, jwt, local and none are
// names.
func TestAnEmptyAuthChainIsRefused(t *testing.T) {
	for _, spec := range []string{",", " , ,", ",,"} {
		_, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Auth: spec, Secret: "s", NodeID: "n", Behavior: "echo"})
		require.Error(t, err, "%q", spec)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%q: %v", spec, err)
	}
	_, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Auth: "carrier-pigeon", Secret: "s", NodeID: "n", Behavior: "echo"})
	require.Error(t, err)
	assert.Contains(t, domain.As(err).Details[0].Message, "custom", "the refusal lists custom among the names")
}

// An explicit empty row for anonymous ("--audience-scopes anonymous=") gives
// anonymous callers no scopes at all: a session route is 401 for them
// (the anonymous audience's scopes lack the route's), where a node without
// the row, or with another audience's, still serves them. It only narrows:
// a signed-in caller keeps its row.
func TestAnEmptyAnonymousRowLeavesAnonymousNoScopes(t *testing.T) {
	status := func(rows map[domain.Audience][]string) (anon, signedIn int) {
		a, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Auth: "jwt", Secret: "s", NodeID: "n", Behavior: "echo", AudienceScopes: rows})
		require.NoError(t, err)
		t.Cleanup(func() { _ = a.Stores.Close(context.Background()) })
		srv := httptest.NewServer(a.Handler)
		defer srv.Close()
		anon, _ = call(t, http.MethodGet, srv.URL+"/v1/me", "", "")
		tok, err := a.Issuer.MintUserToken(context.Background(), "ana", domain.AudienceCustomer, nil, time.Hour)
		require.NoError(t, err)
		signedIn, _ = call(t, http.MethodGet, srv.URL+"/v1/me", tok, "")
		return anon, signedIn
	}
	anon, signed := status(nil)
	assert.Equal(t, http.StatusOK, anon, "no flag: anonymous holds the session scopes, as before")
	assert.Equal(t, http.StatusOK, signed)
	anon, signed = status(map[domain.Audience][]string{"player": {domain.ScopeSessionsRead}})
	assert.Equal(t, http.StatusOK, anon, "another audience's row leaves anonymous alone")
	anon, signed = status(map[domain.Audience][]string{domain.AudienceAnonymous: {}})
	assert.Equal(t, http.StatusUnauthorized, anon)
	assert.Equal(t, http.StatusOK, signed, "a signed-in caller keeps its row")
}
