package auth_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
)

const outsideIssuer = "https://id.example.test/t/1"

// An identity from an outside issuer holds its audience's row capped to the
// session scopes (docs/2026-11-11-design-identity.md §6): no packages:read, never an
// operator's or an admin's scope, whatever the table says. The node's own
// identity of the same audience is unchanged.
func TestScopeTableCapsAnOutsideIdentityToTheSessionScopes(t *testing.T) {
	outside := domain.Identity{Subject: "user:95c9", Audience: "member", Issuer: outsideIssuer, Apps: []string{"demo"}}
	own := domain.Identity{Subject: "m", Audience: "member"}

	def := auth.DefaultScopes()
	assert.ElementsMatch(t, auth.SessionScopes(), def.Scopes(outside), "an unnamed audience from outside: exactly the session scopes")
	assert.ElementsMatch(t, auth.UserScopes(), def.Scopes(own), "the node's own: the user scopes, packages:read among them")

	// a table that (wrongly) names the outside audience an operator
	// audience and gives it admin:write by a row
	tbl, err := auth.NewScopeTable([]domain.Audience{"member", domain.AudienceService},
		map[domain.Audience][]string{"member": {domain.ScopeSessionsRead, domain.ScopeAdminWrite, domain.ScopePackagesRead}})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{domain.ScopeSessionsRead}, tbl.Scopes(outside), "the row capped: what of it is a session scope")
	got := auth.Authorize(outside, tbl)
	assert.Equal(t, domain.CallerOutsider, domain.KindOf(got, false), "never an operator")
	for _, s := range []string{domain.ScopeAdminWrite, domain.ScopeAdminRead, domain.ScopeSessionsReadAll, domain.ScopePackagesRead} {
		assert.False(t, got.Holds(s), "%s", s)
	}
	// the node's own identity of that audience keeps what the table says
	assert.ElementsMatch(t, []string{domain.ScopeSessionsRead, domain.ScopeAdminWrite, domain.ScopePackagesRead, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}, tbl.Scopes(own))
	assert.Equal(t, domain.CallerOperator, domain.KindOf(auth.Authorize(own, tbl), false))

	// the employee row, from outside, is capped too
	emp := domain.Identity{Subject: "user:1", Audience: domain.AudienceEmployee, Issuer: outsideIssuer, Apps: []string{"demo"}}
	assert.ElementsMatch(t, auth.SessionScopes(), def.Scopes(emp))
}

// A development token minted with a name carries it as a claim, and Verify
// reads it into Identity.Name when it is within the display name's bound;
// one that is not is dropped, never a reason to refuse the token.
func TestUserTokenCarriesItsName(t *testing.T) {
	iss, _ := newIssuer(t)
	tok, err := iss.MintUserToken(ctx, "dev-ada", domain.AudienceCustomer, nil, time.Hour, auth.WithName("Ada Lovelace"))
	require.NoError(t, err)
	id, err := iss.Verify(ctx, tok)
	require.NoError(t, err)
	assert.Equal(t, "Ada Lovelace", id.Name)
	assert.Empty(t, id.Issuer, "the node's own token names no issuer")
	assert.Nil(t, id.Apps, "the node's own token names no apps")

	tok, err = iss.MintUserToken(ctx, "dev-bob", domain.AudienceCustomer, nil, time.Hour)
	require.NoError(t, err)
	id, err = iss.Verify(ctx, tok)
	require.NoError(t, err)
	assert.Empty(t, id.Name, "no name, none")

	for _, bad := range []string{strings.Repeat("x", directory.MaxIdentityName+1), "Ada\nLovelace"} {
		tok, err = iss.MintUserToken(ctx, "dev-eve", domain.AudienceCustomer, nil, time.Hour, auth.WithName(bad))
		require.NoError(t, err)
		id, err = iss.Verify(ctx, tok)
		require.NoError(t, err, "a bad name never refuses the token")
		assert.Empty(t, id.Name, "a name over the bound is dropped: %q", bad)
		assert.Equal(t, "dev-eve", id.Subject)
	}
	tok, err = iss.MintUserToken(ctx, "dev-max", domain.AudienceCustomer, nil, time.Hour, auth.WithName(strings.Repeat("é", directory.MaxIdentityName)))
	require.NoError(t, err)
	id, err = iss.Verify(ctx, tok)
	require.NoError(t, err)
	assert.Equal(t, strings.Repeat("é", directory.MaxIdentityName), id.Name, "the bound is characters, not bytes")
}

// The static authenticator hands out its identity's issuer and apps as
// they are, its own copy each call.
func TestStaticCarriesAnOutsideIdentity(t *testing.T) {
	want := domain.Identity{Subject: "user:95c9", Audience: "member", Name: "Pat", Issuer: outsideIssuer, Apps: []string{"demo"}}
	s := auth.NewStatic(map[string]domain.Identity{"tok": want})
	got, _, handled, err := s.Authenticate(ctx, domain.Credential{Scheme: domain.CredentialBearer, Token: "tok"})
	require.NoError(t, err)
	require.True(t, handled)
	assert.Equal(t, want, got)
	got.Apps[0] = "other"
	again, _, _, _ := s.Authenticate(ctx, domain.Credential{Scheme: domain.CredentialBearer, Token: "tok"})
	assert.Equal(t, []string{"demo"}, again.Apps, "each call its own list")
}

// sessions:approve (docs/2026-11-11-design-identity.md §6, model.md §4.1): an audience with
// no row keeps it, so nothing changes by default; an explicit row that leaves
// it out takes it away, an operator audience's included (the operator scopes
// are added beside the row, never in place of it); an outside issuer's
// identity may hold it, the session-scope cap names it.
func TestScopeTableGivesAndTakesSessionsApprove(t *testing.T) {
	approve := domain.ScopeSessionsApprove
	own := func(a domain.Audience) domain.Identity { return domain.Identity{Subject: "s", Audience: a} }

	def := auth.DefaultScopes()
	for _, a := range []domain.Audience{domain.AudienceCustomer, domain.AudienceEmployee, domain.AudienceService, domain.AudienceAnonymous, "martian"} {
		assert.Contains(t, def.Scopes(own(a)), approve, "%s holds it by default", a)
	}
	outside := domain.Identity{Subject: "user:1", Audience: "member", Issuer: outsideIssuer, Apps: []string{"demo"}}
	assert.Contains(t, def.Scopes(outside), approve, "an outside issuer's identity may hold it: the session-scope cap includes it")

	rows, err := auth.ParseAudienceScopes("agent=sessions:create+sessions:read+sessions:write,employee=sessions:create+sessions:read+sessions:write+admin:read,anonymous=sessions:read")
	require.NoError(t, err)
	tbl, err := auth.NewScopeTable(nil, rows)
	require.NoError(t, err)
	assert.NotContains(t, tbl.Scopes(own("agent")), approve, "an explicit row that leaves it out takes it away")
	emp := tbl.Scopes(own(domain.AudienceEmployee))
	assert.NotContains(t, emp, approve, "an operator audience's explicit row too")
	assert.Contains(t, emp, domain.ScopeSessionsReadAll, "and it is still an operator")
	assert.NotContains(t, tbl.Scopes(domain.Identity{Subject: "a", Audience: "agent", Issuer: outsideIssuer, Apps: []string{"demo"}}), approve)
	assert.Contains(t, tbl.Scopes(own(domain.AudienceCustomer)), approve, "audiences with no row keep it")

	_, err = auth.NewScopeTable(nil, map[domain.Audience][]string{"agent": {approve}})
	assert.NoError(t, err, "the scope is a known coarse scope")
	assert.Contains(t, domain.CoarseScopes(), approve)
	assert.True(t, domain.ServiceIdentity("arbor").HasScope(approve), "Arbor's own machinery holds it")
}
