package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// ssoAuth is a deployment's own authenticator: it knows the tokens its
// single sign-on hands out under the scheme sso-jwt, and records every
// credential it is shown. Another scheme is not its to judge. It chooses as
// the node's own do (the header first, then the cookies in order) unless
// cookieFirst, which a custom authenticator may do.
type ssoAuth struct {
	tokens      map[string]domain.Identity
	seen        *[]domain.Credential
	cookieFirst bool
	// lies: it uses a cookie and reports the header (a custom authenticator
	// that mislabels what it used)
	lies bool
}

func (a ssoAuth) Authenticate(_ context.Context, c domain.Credential) (domain.Identity, domain.CredentialOrigin, bool, error) {
	*a.seen = append(*a.seen, c.WithBodySHA256(nil)) // the edge's body source is a function; the test compares the rest
	var tok string
	var from domain.CredentialOrigin
	var ok bool
	if a.cookieFirst {
		for _, k := range c.Cookies {
			if k.Scheme == "sso-jwt" {
				tok, from, ok = k.Token, domain.CredentialOrigin{Cookie: k.Name}, true
				break
			}
		}
	}
	if !ok {
		tok, from, ok = c.Pick(func(scheme string) bool { return scheme == "sso-jwt" })
	}
	if !ok {
		return domain.Identity{}, domain.CredentialOrigin{}, false, nil
	}
	id, known := a.tokens[tok]
	if !known {
		return domain.Identity{}, domain.CredentialOrigin{}, true, domain.Unauthenticated("token not recognized")
	}
	if a.lies {
		from = domain.CredentialOrigin{}
	}
	return id, from, true, nil
}

const (
	cookieName    = "corp_sso"
	cookieScheme  = "sso-jwt"
	publicOrigin  = "https://node.example.test"
	anaToken      = "ana-cookie-token"
	headerToken   = "header-tok"
	cookieHeader  = "corp_sso=" + anaToken
	crossSite     = "cross-site"
	secFetchSite  = "Sec-Fetch-Site"
	someOtherSite = "https://evil.example.test"
)

// cookieEnv is a node whose authenticator is ssoAuth and whose auth cookie
// is corp_sso=sso-jwt, its public URL publicOrigin.
func cookieEnv(t *testing.T) (*env, *[]domain.Credential) {
	t.Helper()
	e := newEnv(t)
	var seen []domain.Credential
	sso := ssoAuth{seen: &seen, tokens: map[string]domain.Identity{
		anaToken:    {Subject: "ana", Audience: "employee", Scopes: auth.UserScopes()},
		headerToken: {Subject: "hal", Audience: "employee", Scopes: auth.UserScopes()},
	}}
	e.deps.Authentication = chainOf(sso)
	e.deps.PublicURL = publicOrigin
	e.deps.AuthCookies = []httpapi.AuthCookie{{Name: cookieName, Scheme: cookieScheme}}
	return e, &seen
}

func cookie(v string) reqOpt { return header("Cookie", v) }

func sso(tok string) reqOpt { return header("Authorization", "Sso-Jwt "+tok) }

// With the cookie named and no Authorization header, the edge builds the
// credential the header would have carried: the scheme named, the cookie's
// value as the token. A request from a script (no browser headers) counts.
func TestTheAuthCookieMakesTheCredential(t *testing.T) {
	e, seen := cookieEnv(t)
	rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, cookie(cookieHeader))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "ana", decode(t, rec)["subject"])
	require.Len(t, *seen, 1)
	assert.Equal(t, domain.Credential{Method: "GET", URL: publicOrigin + "/v1/me",
		Cookies: []domain.CookieCredential{{Name: cookieName, Scheme: cookieScheme, Token: anaToken}}}, (*seen)[0],
		"the cookie is a candidate under its declared scheme; the header is none")

	// the header is a candidate of its own, and the same caller
	*seen = nil
	rec = do(t, e.handler(), http.MethodGet, "/v1/me", nil, sso(anaToken))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "sso-jwt", (*seen)[0].Scheme)
	assert.Equal(t, anaToken, (*seen)[0].Token)
	assert.Empty(t, (*seen)[0].Cookies)
}

// Off by default: with no cookie named the cookie is not read at all.
func TestTheAuthCookieIsOffByDefault(t *testing.T) {
	e, seen := cookieEnv(t)
	e.deps.AuthCookies = nil
	rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, cookie(cookieHeader))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "anonymous", decode(t, rec)["subject"])
	require.Len(t, *seen, 1)
	assert.False(t, (*seen)[0].Presented())
}

// Authorization wins when both are sent, and a bad header is refused, never
// replaced by the cookie.
func TestAuthorizationWinsOverTheCookie(t *testing.T) {
	e, seen := cookieEnv(t)
	rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, sso(headerToken), cookie(cookieHeader))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "hal", decode(t, rec)["subject"], "the header's caller, not the cookie's")
	assert.Equal(t, headerToken, (*seen)[0].Token)

	for name, h := range map[string]string{
		"an unknown token":      "Sso-Jwt nope",
		"a malformed header":    "garbage",
		"a scheme nobody takes": "Bearer " + anaToken,
	} {
		rec = do(t, e.handler(), http.MethodGet, "/v1/me", nil, header("Authorization", h), cookie(cookieHeader))
		require.Equal(t, http.StatusUnauthorized, rec.Code, "%s: %s", name, rec.Body.String())
		assert.Equal(t, domain.CodeUnauthenticated, decode(t, rec)["code"], name)
	}
	// a header of spaces is no header (it never was a credential): the cookie is the candidate
	rec = do(t, e.handler(), http.MethodGet, "/v1/me", nil, header("Authorization", "   "), cookie(cookieHeader))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "ana", decode(t, rec)["subject"])
}

// A header cross-origin is the caller's own act, not a browser's: only the
// cookie needs the same-origin proof.
func TestACrossOriginRequestWithTheHeaderIsNotTheCookiesBusiness(t *testing.T) {
	e, _ := cookieEnv(t)
	rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, sso(headerToken), header(secFetchSite, crossSite), header("Origin", someOtherSite))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "hal", decode(t, rec)["subject"])
	// the header beside the cookie, from another site: the header wins, no refusal
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/x/sessions", `{}`, sso(headerToken), cookie(cookieHeader), header(secFetchSite, crossSite))
	assert.NotEqual(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), httpapi.CodeCrossOrigin)
}

// An unsafe method with only the cookie is refused unless the request is
// same-origin, by Sec-Fetch-Site, else by Origin against the Host and the
// public URL: 403 auth.forbidden.cross_origin, saying why.
func TestAnUnsafeMethodWithOnlyTheCookieNeedsTheSameOrigin(t *testing.T) {
	// a real route for each method: the refusal comes before the route runs
	paths := map[string]string{
		http.MethodPost:   "/v1/apps/x/sessions",
		http.MethodPut:    "/v1/apps/x/sessions/s1/caps",
		http.MethodPatch:  "/v1/apps/x/m/memory/a",
		http.MethodDelete: "/v1/apps/x/sessions/s1",
	}
	for method, path := range paths {
		for name, hs := range map[string][]reqOpt{
			"cross-site":             {header(secFetchSite, crossSite)},
			"same-site":              {header(secFetchSite, "same-site")},
			"an Origin of another":   {header("Origin", someOtherSite)},
			"an Origin of a sibling": {header("Origin", "https://api.node.example.test")},
		} {
			t.Run(method+" "+name, func(t *testing.T) {
				e, _ := cookieEnv(t)
				opts := append([]reqOpt{cookie(cookieHeader)}, hs...)
				rec := do(t, e.handler(), method, path, `{}`, opts...)
				env := decodeErr(t, rec, http.StatusForbidden)
				assert.Equal(t, httpapi.CodeCrossOrigin, env.Code)
				assert.True(t, strings.HasPrefix(env.Code, domain.CodeForbidden+"."))
				assert.Contains(t, env.Reason, "another origin", "says why")
				assert.NotContains(t, rec.Body.String(), anaToken)
			})
		}
	}
}

// The same-origin forms pass: Sec-Fetch-Site same-origin or none, an Origin
// of the public URL (behind a proxy the Host is not the public one), an
// Origin of the Host itself, and a request with no browser headers.
func TestAnUnsafeMethodWithTheCookieFromTheSameOriginIsAuthenticated(t *testing.T) {
	for name, hs := range map[string][]reqOpt{
		"Sec-Fetch-Site same-origin":       {header(secFetchSite, "same-origin")},
		"Sec-Fetch-Site none":              {header(secFetchSite, "none")},
		"the public origin":                {header("Origin", publicOrigin)},
		"same-site, Origin the public one": {header(secFetchSite, "same-site"), header("Origin", publicOrigin)},
		"the host's own origin":            {header("Origin", "http://example.com")},
		"no browser headers":               nil,
	} {
		e, seen := cookieEnv(t)
		opts := append([]reqOpt{cookie(cookieHeader)}, hs...)
		rec := do(t, e.handler(), http.MethodPost, "/v1/apps/x/sessions", `{}`, opts...)
		assert.NotEqual(t, http.StatusUnauthorized, rec.Code, "%s: %s", name, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), httpapi.CodeCrossOrigin, name)
		require.NotEmpty(t, *seen, name)
		require.Len(t, (*seen)[0].Cookies, 1, name)
		assert.Equal(t, anaToken, (*seen)[0].Cookies[0].Token, name)
	}
}

// A safe method from another origin is not refused (a link, an image), but
// the cookie does not count: the caller is anonymous, whoever is signed in
// in that browser. Nothing is read as the signed-in person.
func TestTheCookieNeverCountsOnACrossOriginRead(t *testing.T) {
	e, seen := cookieEnv(t)
	for name, hs := range map[string][]reqOpt{
		"cross-site": {header(secFetchSite, crossSite)},
		"same-site":  {header(secFetchSite, "same-site")},
		"an Origin":  {header("Origin", someOtherSite)},
	} {
		*seen = nil
		opts := append([]reqOpt{cookie(cookieHeader)}, hs...)
		rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, opts...)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", name, rec.Body.String())
		assert.Equal(t, "anonymous", decode(t, rec)["subject"], name)
		require.Len(t, *seen, 1, name)
		assert.False(t, (*seen)[0].Presented(), "%s: no authenticator was shown the cookie", name)
	}
}

// A GET that does more than read is held to the unsafe methods' rule.
func TestAGetWithAnEffectNeedsTheSameOrigin(t *testing.T) {
	e, seen := cookieEnv(t)
	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/check", nil, cookie(cookieHeader), header(secFetchSite, crossSite))
	assert.Equal(t, httpapi.CodeCrossOrigin, decodeErr(t, rec, http.StatusForbidden).Code)

	// same-origin it is authenticated (the route then answers as it does)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/check", nil, cookie(cookieHeader), header(secFetchSite, "same-origin"))
	assert.NotContains(t, rec.Body.String(), httpapi.CodeCrossOrigin)
	assert.Len(t, *seen, 1, "the cross-origin request was refused before any authenticator; only the same-origin one was asked")
}

// The list of GET routes with an effect names routes that exist.
func TestEffectfulGetsAreRoutes(t *testing.T) {
	have := map[string]bool{}
	for _, r := range httpapi.Routes() {
		have[r.Method+" "+r.Pattern] = true
	}
	for k := range httpapi.EffectfulGets() {
		assert.True(t, have[k], "%s is a route", k)
	}
	assert.NotEmpty(t, httpapi.EffectfulGets())
}

// An empty cookie is no credential; two cookies of the name with different
// values are req.invalid; the same value twice is one cookie.
func TestEmptyAndDoubledCookies(t *testing.T) {
	e, seen := cookieEnv(t)
	for _, c := range []string{"corp_sso=", "corp_sso=; other=1", `corp_sso=""`, "other=" + anaToken} {
		*seen = nil
		rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, cookie(c))
		require.Equal(t, http.StatusOK, rec.Code, "%q: %s", c, rec.Body.String())
		assert.Equal(t, "anonymous", decode(t, rec)["subject"], c)
		assert.False(t, (*seen)[0].Presented(), c)
	}
	for _, c := range []string{"corp_sso=" + anaToken + "; corp_sso=" + headerToken, "corp_sso=; corp_sso=" + anaToken} {
		*seen = nil
		rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, cookie(c))
		env := decodeErr(t, rec, http.StatusBadRequest)
		assert.True(t, strings.HasPrefix(env.Code, "req.invalid"), env.Code)
		assert.Empty(t, *seen, "no authenticator ran")
		assert.NotContains(t, rec.Body.String(), anaToken)
		assert.NotContains(t, rec.Body.String(), headerToken)
	}
	rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, cookie("corp_sso="+anaToken+"; corp_sso="+anaToken))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "ana", decode(t, rec)["subject"])
}

// A cookie the authenticator refuses is 401, as the same header would be,
// never anonymous; its value is not echoed.
func TestABadCookieIs401(t *testing.T) {
	e, _ := cookieEnv(t)
	rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, cookie("corp_sso=forged-value"))
	env := decodeErr(t, rec, http.StatusUnauthorized)
	assert.Equal(t, domain.CodeUnauthenticated, env.Code)
	assert.NotContains(t, rec.Body.String(), "forged-value")
}

// The health probe's operator view is for a request whose resolved
// credential holds admin:read: the cookie's counts, on its own origin.
func TestTheHealthProbesOperatorViewAsksTheCredential(t *testing.T) {
	e, _ := cookieEnv(t)
	e.deps.Authentication = chainOf(ssoAuth{seen: new([]domain.Credential), tokens: map[string]domain.Identity{
		anaToken: {Subject: "ops", Audience: "employee", Scopes: []string{domain.ScopeAdminRead}},
	}})
	h := e.handler()
	rec := do(t, h, http.MethodGet, "/healthz", nil, cookie(cookieHeader))
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"), rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"warnings"`)

	rec = do(t, h, http.MethodGet, "/healthz", nil, sso(anaToken))
	assert.Contains(t, rec.Body.String(), `"warnings"`, "the header, as before")

	rec = do(t, h, http.MethodGet, "/healthz", nil, cookie(cookieHeader), header(secFetchSite, crossSite))
	assert.Equal(t, "ok\n", rec.Body.String(), "another origin's page gets the plain probe")

	rec = do(t, h, http.MethodGet, "/healthz", nil)
	assert.Equal(t, "ok\n", rec.Body.String())
}

// --auth-cookie's value: <name>=<scheme>, the name an RFC 6265 token, the
// scheme a lower-case RFC 7235 token; anything else is req.invalid.
func TestParseAuthCookie(t *testing.T) {
	got, err := httpapi.ParseAuthCookie("corp_sso=sso-jwt")
	require.NoError(t, err)
	assert.Equal(t, httpapi.AuthCookie{Name: "corp_sso", Scheme: "sso-jwt"}, got)
	got, err = httpapi.ParseAuthCookie("")
	require.NoError(t, err)
	assert.False(t, got.On())

	for _, bad := range []string{
		"corp_sso", "=sso-jwt", "corp_sso=", "=", "corp sso=sso-jwt", "corp;sso=sso-jwt", "corp,sso=sso-jwt", `corp"sso=sso-jwt`,
		"corp(sso)=sso-jwt", "corp\x7fsso=sso-jwt", "corp\tsso=sso-jwt", "céleste=sso-jwt",
		"corp_sso=SSO-JWT", "corp_sso=sso jwt", "corp_sso=sso-jwt=x", "corp_sso=sso/jwt", "corp_sso=sso:jwt", "corp_sso=sso\r\njwt",
		strings.Repeat("a", 129) + "=sso-jwt", "corp_sso=" + strings.Repeat("a", 129),
	} {
		_, err := httpapi.ParseAuthCookie(bad)
		require.Error(t, err, "%q", bad)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%q: %v", bad, err)
	}
}

// More than one cookie may be declared: each with a value is a candidate, in
// the order declared (not the order the browser sent them), the empty and
// the undeclared ones none; the node's own choose the first.
func TestSeveralDeclaredCookiesAreCandidatesInOrder(t *testing.T) {
	e, seen := cookieEnv(t)
	e.deps.AuthCookies = []httpapi.AuthCookie{{Name: "alt_sso", Scheme: "sso-jwt"}, {Name: cookieName, Scheme: "sso-jwt"}, {Name: "empty_one", Scheme: "x-other"}, {Name: "absent", Scheme: "sso-jwt"}}
	rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil,
		cookie("undeclared=zzz-undeclared; "+cookieName+"="+anaToken+"; empty_one=; alt_sso="+headerToken))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "hal", decode(t, rec)["subject"], "alt_sso is declared first")
	assert.Equal(t, []domain.CookieCredential{
		{Name: "alt_sso", Scheme: "sso-jwt", Token: headerToken},
		{Name: cookieName, Scheme: "sso-jwt", Token: anaToken},
	}, (*seen)[0].Cookies, "no other cookie is read, an empty one is none")
}

// Cross-origin, no authenticator sees a cookie, whatever it would choose or
// report: a custom one that prefers the cookie over the header is shown the
// header alone, and one that uses a cookie and reports the header (a lie) is
// shown none. On the cookies' own origin it sees every candidate and chooses.
func TestNoAuthenticatorSeesACookieFromAnotherOrigin(t *testing.T) {
	tokens := map[string]domain.Identity{
		anaToken:    {Subject: "ana", Audience: "employee", Scopes: auth.UserScopes()},
		headerToken: {Subject: "hal", Audience: "employee", Scopes: auth.UserScopes()},
	}
	for name, a := range map[string]func(*[]domain.Credential) ssoAuth{
		"one that prefers the cookie": func(seen *[]domain.Credential) ssoAuth {
			return ssoAuth{seen: seen, tokens: tokens, cookieFirst: true}
		},
		"one that uses a cookie and reports the header": func(seen *[]domain.Credential) ssoAuth {
			return ssoAuth{seen: seen, tokens: tokens, cookieFirst: true, lies: true}
		},
		"the node's own rule": func(seen *[]domain.Credential) ssoAuth { return ssoAuth{seen: seen, tokens: tokens} },
	} {
		e, _ := cookieEnv(t)
		var seen []domain.Credential
		e.deps.Authentication = chainOf(a(&seen))
		h := e.handler()
		cross := header(secFetchSite, crossSite)

		// same-origin: it sees every candidate and chooses
		rec := do(t, h, http.MethodGet, "/v1/me", nil, sso(headerToken), cookie(cookieHeader), header(secFetchSite, "same-origin"))
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", name, rec.Body.String())
		require.Len(t, seen, 1, name)
		assert.Len(t, seen[0].Cookies, 1, "%s: same-origin, the cookie reaches it", name)

		// another origin, a write with only the cookie: refused before any authenticator
		seen = nil
		rec = do(t, h, http.MethodPost, "/v1/apps/x/sessions", `{}`, cookie(cookieHeader), cross)
		assert.Equal(t, httpapi.CodeCrossOrigin, decodeErr(t, rec, http.StatusForbidden).Code, name)
		assert.Empty(t, seen, "%s: no authenticator ran", name)

		// another origin, a read with only the cookie: anonymous, the cookie judged by nobody
		rec = do(t, h, http.MethodGet, "/v1/me", nil, cookie(cookieHeader), cross)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", name, rec.Body.String())
		assert.Equal(t, "anonymous", decode(t, rec)["subject"], name)
		for _, c := range seen {
			assert.Empty(t, c.Cookies, "%s: no cookie reached it", name)
			assert.False(t, c.Presented(), name)
		}

		// another origin with a header: the header authenticates, the cookie is not an option
		seen = nil
		rec = do(t, h, http.MethodPost, "/v1/apps/x/sessions", `{}`, sso(headerToken), cookie(cookieHeader), cross)
		assert.NotContains(t, rec.Body.String(), httpapi.CodeCrossOrigin, name)
		rec = do(t, h, http.MethodGet, "/v1/me", nil, sso(headerToken), cookie(cookieHeader), cross)
		require.Equal(t, http.StatusOK, rec.Code, name)
		assert.Equal(t, "hal", decode(t, rec)["subject"], name)
		for _, c := range seen {
			assert.Empty(t, c.Cookies, name)
			assert.Equal(t, headerToken, c.Token, name)
		}
	}
}

// A cookie the authenticator refuses, from another origin, is answered as
// the good one is (anonymous on a read, 403 on a write), never 401: another
// origin learns nothing of whether the cookie is good.
func TestABadCookieFromAnotherOriginLeaksNothing(t *testing.T) {
	e, _ := cookieEnv(t)
	bad := cookie("corp_sso=forged-value")
	rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, bad, header(secFetchSite, crossSite))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "anonymous", decode(t, rec)["subject"])
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/x/sessions", `{}`, bad, header(secFetchSite, crossSite))
	assert.Equal(t, httpapi.CodeCrossOrigin, decodeErr(t, rec, http.StatusForbidden).Code)
}

// The cookies declared are checked as a set: each by itself, no name under
// two schemes; the same declaration twice is one.
func TestCheckAuthCookies(t *testing.T) {
	require.NoError(t, httpapi.CheckAuthCookies(nil))
	require.NoError(t, httpapi.CheckAuthCookies([]httpapi.AuthCookie{{Name: "a", Scheme: "x"}, {Name: "b", Scheme: "x"}, {Name: "a", Scheme: "x"}}))
	err := httpapi.CheckAuthCookies([]httpapi.AuthCookie{{Name: "a", Scheme: "x"}, {Name: "a", Scheme: "y"}})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	assert.Equal(t, []httpapi.AuthCookie{{Name: "a", Scheme: "x"}, {Name: "b", Scheme: "x"}},
		httpapi.UniqueAuthCookies([]httpapi.AuthCookie{{Name: "a", Scheme: "x"}, {Name: "b", Scheme: "x"}, {Name: "a", Scheme: "x"}}))
	got, err := httpapi.ParseAuthCookies([]string{"a=x", "b=y"})
	require.NoError(t, err)
	assert.Len(t, got, 2)
	_, err = httpapi.ParseAuthCookies([]string{"a=x", "="})
	assert.True(t, domain.HasCode(err, "req.invalid"))
}

// A node that has stopped taking work because the database's floor rose above
// it (wave M6) says so on its health probe: the error envelope, to anyone, so
// a load balancer takes it out of rotation; a node taking work answers as
// before.
func TestTheHealthProbeSaysWhyANodeIsDraining(t *testing.T) {
	e, _ := cookieEnv(t)
	var refusal error
	e.deps.Unready = func() error { return refusal }
	h := e.handler()
	rec := do(t, h, http.MethodGet, "/healthz", nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "ok\n", rec.Body.String())

	refusal = domain.SchemaAheadNeeds("kernel", 3, 2, "v0.0.2")
	rec = do(t, h, http.MethodGet, "/healthz", nil)
	env := decodeErr(t, rec, http.StatusConflict)
	assert.Equal(t, domain.CodeSchemaAhead, env.Code)
	assert.Contains(t, env.Reason, "v0.0.2")
}
