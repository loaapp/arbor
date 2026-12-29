// Package authtest is the contract suite every domain.Authenticator passes
// (docs/2026-11-11-design-identity.md §2.4): Run on the in-memory authenticator
// (auth.Static) and on each of the node's own (jwt, users on each
// directory store, local). The scenarios are the contract's seven points
// (§2.2); a behavior difference between two implementations is a bug in
// the abstraction.
package authtest

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The scenarios, by the names a Harness's NotApplicable keys.
const (
	ScenarioOneJob       = "OneJob"          // 1: the good credential's identity, its scopes only what it carries
	ScenarioStepsAside   = "StepsAside"      // 2: another's credential, another scheme, an empty one
	ScenarioWellFormed   = "WellFormed"      // 3: subject, audience, Internal, Ext
	ScenarioRefusal      = "Refusal"         // 4: a malformed credential is auth.unauthenticated
	ScenarioUnreachable  = "Unreachable"     // 4: a provider that cannot decide is unavailable, retryable
	ScenarioExpiry       = "Expiry"          // 5: the injected clock moved past the credential's life
	ScenarioDoneContext  = "DoneContext"     // 6: a done context is unavailable and reads nothing
	ScenarioNoCredential = "NoCredentialOut" // 7: nothing of the credential in an answer
	ScenarioCandidates   = "Candidates"      // 8: header first, then the declared cookies in order; a cookie is never a replacement; the answer says which was used
)

// Harness is one implementation under test, fresh for each scenario.
type Harness struct {
	// Authenticator is the implementation.
	Authenticator domain.Authenticator
	// Good is a credential it accepts; Want the identity's subject and
	// audience, Scopes exactly the scopes the credential carries (nil for
	// none).
	Good     domain.Credential
	Subject  string
	Audience domain.Audience
	Scopes   []string
	// Ext is the type of the extension the implementation documents on its
	// identities, "" for none (the identity's Ext is then empty).
	Ext string
	// Other is a credential of another authenticator: this one steps
	// aside from it.
	Other domain.Credential
	// Malformed is a credential this implementation recognizes as its own
	// and refuses.
	Malformed domain.Credential
	// Expire moves the injected clock (or the provider's state) so that
	// Good has expired.
	Expire func(t *testing.T)
	// Unreachable makes the provider unable to decide (its store down).
	Unreachable func(t *testing.T)
	// Reads counts the reads the implementation made of its store (nil:
	// the implementation reads no store).
	Reads func() int
	// LocalTrust says the implementation handles an empty credential from
	// the loopback interface (the local profile's loopback trust, the one
	// implementation that may).
	LocalTrust bool
	// NotApplicable names each scenario that does not apply to this
	// implementation and why (the local profile has no expiry and no
	// store to lose). The suite skips such a scenario by this declaration
	// and fails one whose material the harness leaves out without it.
	NotApplicable map[string]string
}

// Run runs every scenario on a fresh harness from open.
func Run(t *testing.T, open func(t *testing.T) Harness) {
	for _, sc := range []struct {
		name string
		run  func(t *testing.T, h Harness)
	}{
		{ScenarioOneJob, oneJob},
		{ScenarioStepsAside, stepsAside},
		{ScenarioWellFormed, wellFormed},
		{ScenarioRefusal, refusal},
		{ScenarioUnreachable, unreachable},
		{ScenarioExpiry, expiry},
		{ScenarioDoneContext, doneContext},
		{ScenarioNoCredential, noCredentialOut},
		{ScenarioCandidates, candidates},
	} {
		t.Run(sc.name, func(t *testing.T) {
			h := open(t)
			if why, ok := h.NotApplicable[sc.name]; ok {
				require.NotEmpty(t, why, "a scenario declared not applicable says why")
				t.Skipf("not applicable, by the harness's declaration: %s", why)
			}
			require.NotNil(t, h.Authenticator, "the harness gives the implementation")
			sc.run(t, h)
		})
	}
}

// 1. One job: the good credential answers its identity, and the scopes it
// returns are only those the credential itself carries.
func oneJob(t *testing.T, h Harness) {
	ctx := context.Background()
	id, _, ok, err := h.Authenticator.Authenticate(ctx, h.Good)
	require.NoError(t, err)
	require.True(t, ok, "the good credential is handled")
	assert.Equal(t, h.Subject, id.Subject)
	assert.Equal(t, h.Audience, id.Audience)
	assert.ElementsMatch(t, h.Scopes, id.Scopes, "the scopes the credential carries, and no others")
	again, _, ok, err := h.Authenticator.Authenticate(ctx, h.Good)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, id.Subject, again.Subject, "the same credential answers the same caller")
}

// 2. Steps aside cleanly: a credential it does not recognize is ok false
// with no error, and the empty credential is never handled by anyone but
// the local profile's loopback trust.
func stepsAside(t *testing.T, h Harness) {
	ctx := context.Background()
	require.True(t, h.Other.Presented(), "the harness gives another authenticator's credential")
	other := map[string]domain.Credential{
		"another authenticator's":      h.Other,
		"the good token, scheme dpop":  {Scheme: "dpop", Token: h.Good.Token, Proof: "eyJ.proof.x"},
		"the good token, scheme basic": {Scheme: "basic", Token: h.Good.Token},
		"empty":                        {},
	}
	if !h.LocalTrust {
		other["empty, from loopback"] = domain.Credential{Local: true}
	}
	for name, c := range other {
		id, _, ok, err := h.Authenticator.Authenticate(ctx, c)
		assert.NoError(t, err, name)
		assert.False(t, ok, name)
		assert.Equal(t, domain.Identity{}, id, "%s: nothing answered", name)
	}
	if h.LocalTrust {
		_, _, ok, err := h.Authenticator.Authenticate(ctx, domain.Credential{Local: true})
		require.NoError(t, err)
		assert.True(t, ok, "the loopback trust handles an empty credential from loopback")
	}
	// stepping aside had no effect: the good credential still answers
	_, _, ok, err := h.Authenticator.Authenticate(ctx, h.Good)
	require.NoError(t, err)
	assert.True(t, ok)
}

// 3. A well-formed identity: a subject, a well-formed audience that is
// never anonymous or authenticated, Internal false, Ext empty unless the
// implementation documents its type.
func wellFormed(t *testing.T, h Harness) {
	id, _, ok, err := h.Authenticator.Authenticate(context.Background(), h.Good)
	require.NoError(t, err)
	require.True(t, ok)
	assert.NotEmpty(t, id.Subject)
	assert.True(t, domain.ValidAudience(id.Audience), "audience %q", id.Audience)
	assert.NotEqual(t, domain.AudienceAnonymous, id.Audience)
	assert.NotEqual(t, domain.AudienceAuthenticated, id.Audience)
	assert.False(t, id.Internal, "no credential carries Internal")
	for _, e := range id.Ext {
		assert.Equal(t, h.Ext, e.Type, "an extension of the documented type only")
	}
	if h.Ext == "" {
		assert.Empty(t, id.Ext)
	}
}

// 4. Refusals are authentication's codes: a recognized credential that
// fails is auth.unauthenticated with a reason that never echoes it.
func refusal(t *testing.T, h Harness) {
	require.True(t, h.Malformed.Presented(), "the harness gives a malformed credential, or declares the scenario not applicable")
	_, _, ok, err := h.Authenticator.Authenticate(context.Background(), h.Malformed)
	require.Error(t, err)
	assert.True(t, ok, "a recognized credential that fails is handled")
	assertRefusal(t, err, domain.CodeUnauthenticated, h.Malformed)
}

// 4. A provider that cannot decide is unavailable, retryable, never
// auth.forbidden.
func unreachable(t *testing.T, h Harness) {
	require.NotNil(t, h.Unreachable, "the harness makes the provider unreachable, or declares the scenario not applicable")
	h.Unreachable(t)
	_, _, _, err := h.Authenticator.Authenticate(context.Background(), h.Good)
	require.Error(t, err)
	assertRefusal(t, err, domain.CodeUnavailable, h.Good)
	assert.True(t, domain.As(err).Retryable, "unavailable is retryable")
}

// 5. Time is the injected clock: moved past the credential's life, the
// good credential is auth.unauthenticated.
func expiry(t *testing.T, h Harness) {
	require.NotNil(t, h.Expire, "the harness expires the good credential, or declares the scenario not applicable")
	_, _, ok, err := h.Authenticator.Authenticate(context.Background(), h.Good)
	require.NoError(t, err)
	require.True(t, ok, "good before")
	h.Expire(t)
	_, _, ok, err = h.Authenticator.Authenticate(context.Background(), h.Good)
	require.Error(t, err)
	assert.True(t, ok)
	assertRefusal(t, err, domain.CodeUnauthenticated, h.Good)
	assert.Contains(t, domain.As(err).Reason, "expired", "the reason names the class of failure")
}

// 6. A done context is refused as unavailable and reads nothing, whatever
// the credential.
func doneContext(t *testing.T, h Harness) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := 0
	if h.Reads != nil {
		before = h.Reads()
	}
	for name, c := range map[string]domain.Credential{"good": h.Good, "other": h.Other, "empty": {}, "empty, loopback": {Local: true}} {
		_, _, _, err := h.Authenticator.Authenticate(ctx, c)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", name, err)
	}
	if h.Reads != nil {
		assert.Equal(t, before, h.Reads(), "a done context reads nothing")
	}
}

// 7. No personal data leaves it: nothing of the credential is in what it
// answers, an identity or a refusal.
func noCredentialOut(t *testing.T, h Harness) {
	ctx := context.Background()
	id, _, _, err := h.Authenticator.Authenticate(ctx, h.Good)
	require.NoError(t, err)
	for _, s := range []string{fmt.Sprintf("%v", id), fmt.Sprintf("%+v", id), fmt.Sprintf("%#v", id)} {
		assert.NotContains(t, s, h.Good.Token, "the identity carries nothing of the token")
	}
	if h.Malformed.Presented() {
		_, _, _, err := h.Authenticator.Authenticate(ctx, h.Malformed)
		require.Error(t, err)
		assertRefusal(t, err, domain.CodeUnauthenticated, h.Malformed)
	}
}

// assertRefusal checks err is a domain error under code, never
// auth.forbidden, whose reason and details never echo c's token.
func assertRefusal(t *testing.T, err error, code string, c domain.Credential) {
	t.Helper()
	de := domain.As(err)
	require.NotNil(t, de, "a domain.Error: %v", err)
	assert.True(t, domain.HasCode(err, code), "want %s, got %v", code, err)
	assert.False(t, domain.HasCode(err, domain.CodeForbidden), "an authenticator never answers auth.forbidden")
	if c.Token == "" {
		return
	}
	assert.NotContains(t, de.Reason, c.Token, "the reason never echoes the credential")
	for _, d := range de.Details {
		assert.False(t, strings.Contains(d.Message, c.Token) || strings.Contains(d.Value, c.Token), "a detail never echoes the credential")
	}
}

// asCookie is c's credential presented as the declared cookie name instead
// of in the Authorization header.
func asCookie(name string, c domain.Credential) domain.CookieCredential {
	return domain.CookieCredential{Name: name, Scheme: c.Scheme, Token: c.Token}
}

// foreignCookie is a declared cookie under a scheme no authenticator of the
// node takes.
func foreignCookie(name string) domain.CookieCredential {
	return domain.CookieCredential{Name: name, Scheme: "x-foreign-sso", Token: "foreign-value"}
}

// 8. The candidates (the edge hands over the Authorization header and the
// declared cookies, in order; the authenticator chooses and says which it
// used). The node's own keep "header first, then the cookies in declared
// order": the header is the only candidate judged when there is one, so a
// header it refuses is refused and never replaced by a cookie; with no
// header, the first cookie under a scheme it takes. A request that carries
// only a cookie has presented a credential: no loopback trust.
func candidates(t *testing.T, h Harness) {
	ctx := context.Background()
	auth := func(c domain.Credential) (domain.Identity, domain.CredentialOrigin, bool, error) {
		return h.Authenticator.Authenticate(ctx, c)
	}

	// the header is the header: it says so
	id, from, ok, err := auth(h.Good)
	require.NoError(t, err)
	require.True(t, ok)
	assert.False(t, from.FromCookie(), "a header credential is from the header")
	assert.Equal(t, h.Subject, id.Subject)

	// the same credential in a declared cookie is the same caller, from that cookie
	only := domain.Credential{Cookies: []domain.CookieCredential{asCookie("sso", h.Good)}}
	got, from, ok, err := auth(only)
	require.NoError(t, err)
	require.True(t, ok, "a cookie under a scheme it takes is a credential")
	assert.Equal(t, h.Subject, got.Subject)
	assert.Equal(t, domain.CredentialOrigin{Cookie: "sso"}, from, "it says which cookie it used")

	// the header wins when both are sent: the header's caller, from the header
	both := domain.Credential{Scheme: h.Good.Scheme, Token: h.Good.Token, Cookies: []domain.CookieCredential{asCookie("sso", h.Other)}}
	got, from, ok, err = auth(both)
	require.NoError(t, err)
	require.True(t, ok)
	assert.False(t, from.FromCookie())
	assert.Equal(t, h.Subject, got.Subject)

	// a header this authenticator does not take is not replaced by a cookie it would
	foreignHeader := domain.Credential{Scheme: "x-foreign-sso", Token: "foreign-value", Cookies: []domain.CookieCredential{asCookie("sso", h.Good)}}
	got, from, ok, err = auth(foreignHeader)
	require.NoError(t, err)
	assert.False(t, ok, "the header is the only candidate it judges, and it is not its own")
	assert.Equal(t, domain.Identity{}, got)
	assert.False(t, from.FromCookie())

	// the cookies are tried in declared order: one under a scheme it does
	// not take is passed over, the next is used
	got, from, ok, err = auth(domain.Credential{Cookies: []domain.CookieCredential{foreignCookie("first"), asCookie("second", h.Good)}})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, h.Subject, got.Subject)
	assert.Equal(t, "second", from.Cookie)

	// a header it refuses is refused, never replaced by the good cookie
	if h.Malformed.Presented() {
		bad := domain.Credential{Scheme: h.Malformed.Scheme, Token: h.Malformed.Token, Cookies: []domain.CookieCredential{asCookie("sso", h.Good)}}
		got, _, ok, err = auth(bad)
		require.Error(t, err, "the refused header is refused")
		assert.True(t, ok)
		assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated))
		assert.Equal(t, domain.Identity{}, got, "and the cookie's caller is nowhere in the answer")

		// and the first cookie it takes is the one it judges: a bad one
		// first is refused, the good one after it is not a second chance
		bad = domain.Credential{Cookies: []domain.CookieCredential{asCookie("bad", h.Malformed), asCookie("good", h.Good)}}
		got, _, ok, err = auth(bad)
		require.Error(t, err)
		assert.True(t, ok)
		assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated))
		assert.Equal(t, domain.Identity{}, got)
	}

	// a cookie is a presented credential: a request from loopback with only
	// a cookie it does not take is not the credential-less caller the local
	// profile's loopback trust is for
	got, _, ok, err = auth(domain.Credential{Local: true, Cookies: []domain.CookieCredential{foreignCookie("sso")}})
	require.NoError(t, err)
	assert.False(t, ok, "a cookie-only request is handled by its cookie or not at all")
	assert.Equal(t, domain.Identity{}, got)
	assert.True(t, (domain.Credential{Cookies: []domain.CookieCredential{foreignCookie("sso")}}).Presented())
}
