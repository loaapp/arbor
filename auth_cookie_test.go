package arbor_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// ssoOwn is a deployment's own authenticator for the cookie tests: tokens
// under the scheme sso-jwt.
type ssoOwn map[string]domain.Identity

func (a ssoOwn) Authenticate(_ context.Context, c domain.Credential) (domain.Identity, domain.CredentialOrigin, bool, error) {
	tok, from, ok := c.Pick(func(scheme string) bool { return scheme == "sso-jwt" })
	if !ok {
		return domain.Identity{}, domain.CredentialOrigin{}, false, nil
	}
	id, known := a[tok]
	if !known {
		return domain.Identity{}, domain.CredentialOrigin{}, true, domain.Unauthenticated("token not recognized")
	}
	return id, from, true, nil
}

const (
	cookiePublic = "https://node.example.test"
	cookieListed = "https://app.example.test"
	cookieSecret = "sso-secret-value-0f3a9c1d"
)

func cookieIdentities() ssoOwn {
	return ssoOwn{cookieSecret: {Subject: "ana", Audience: "customer"}}
}

func cookieDo(t *testing.T, h http.Handler, method, path, body string, hdr map[string]string) (int, map[string]any, http.Header) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, rec.Header()
}

func cookieNode(t *testing.T, cfg arbor.Config, opts ...arbor.Option) *arbor.App {
	t.Helper()
	cfg.InMemory, cfg.NodeID, cfg.Behavior, cfg.Secret, cfg.Auth = true, "n", "echo", "s", "custom"
	cfg.PublicURL = cookiePublic
	a, err := arbor.New(context.Background(), cfg, append([]arbor.Option{arbor.WithAuthenticator(cookieIdentities())}, opts...)...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Stores.Close(context.Background()) })
	return a
}

// The flag and the option both turn the cookie on, end to end; without
// either the cookie is nothing.
func TestTheAuthCookieFlagAndOption(t *testing.T) {
	ck := map[string]string{"Cookie": "corp_sso=" + cookieSecret}
	for name, a := range map[string]*arbor.App{
		"flag":   cookieNode(t, arbor.Config{AuthCookies: []string{"corp_sso=sso-jwt"}}),
		"option": cookieNode(t, arbor.Config{}, arbor.WithAuthCookie("corp_sso", "sso-jwt")),
		"both":   cookieNode(t, arbor.Config{AuthCookies: []string{"corp_sso=sso-jwt"}}, arbor.WithAuthCookie("corp_sso", "sso-jwt")),
	} {
		code, body, _ := cookieDo(t, a.Handler, http.MethodGet, "/v1/me", "", ck)
		require.Equal(t, http.StatusOK, code, name)
		assert.Equal(t, "ana", body["subject"], name)
	}
	off := cookieNode(t, arbor.Config{})
	code, body, _ := cookieDo(t, off.Handler, http.MethodGet, "/v1/me", "", ck)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "anonymous", body["subject"], "off by default")
}

// CORS: a listed origin may read the API with credentials, but the cookie
// never counts on its requests, so its page can never act as the signed-in
// person: a read is anonymous, a write is refused.
func TestTheAuthCookieNeverCountsForAListedCORSOrigin(t *testing.T) {
	a := cookieNode(t, arbor.Config{AuthCookies: []string{"corp_sso=sso-jwt"}, CORSOrigins: []string{cookieListed}})
	hdr := map[string]string{"Cookie": "corp_sso=" + cookieSecret, "Origin": cookieListed, "Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "cors"}

	code, body, h := cookieDo(t, a.Handler, http.MethodGet, "/v1/me", "", hdr)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, cookieListed, h.Get("Access-Control-Allow-Origin"), "the origin is listed: CORS answers it")
	assert.Equal(t, "true", h.Get("Access-Control-Allow-Credentials"))
	assert.Equal(t, "anonymous", body["subject"], "and still the cookie is no credential there")

	code, body, h = cookieDo(t, a.Handler, http.MethodPost, "/v1/apps/x/sessions", `{}`, hdr)
	require.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, "auth.forbidden.cross_origin", body["code"])
	assert.Equal(t, cookieListed, h.Get("Access-Control-Allow-Origin"), "the page can read why")

	// the console's own origin (the public URL) is the same origin
	hdr = map[string]string{"Cookie": "corp_sso=" + cookieSecret, "Origin": cookiePublic}
	code, body, _ = cookieDo(t, a.Handler, http.MethodGet, "/v1/me", "", hdr)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "ana", body["subject"])
}

// The boot refuses a bad cookie, req.invalid on auth_cookie, and two
// different cookies from the flag and the option.
func TestTheBootRefusesABadAuthCookie(t *testing.T) {
	boot := func(cfg arbor.Config, opts ...arbor.Option) error {
		cfg.InMemory, cfg.NodeID, cfg.Behavior, cfg.Secret, cfg.Auth = true, "n", "echo", "s", "custom"
		a, err := arbor.New(context.Background(), cfg, opts...)
		if a != nil {
			_ = a.Stores.Close(context.Background())
		}
		return err
	}
	requireRefused := func(err error, what string) {
		t.Helper()
		require.Error(t, err, what)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", what, err)
		e := domain.As(err)
		require.NotNil(t, e, what)
		require.NotEmpty(t, e.Details, what)
		assert.Equal(t, "auth_cookie", e.Details[0].Field, what)
	}
	for _, bad := range []string{"=", "corp_sso", "=sso-jwt", "corp_sso=", "bad name=sso-jwt", "a;b=sso-jwt", "corp_sso=SSO", "corp_sso=sso jwt", "corp_sso=sso-jwt\r\n"} {
		requireRefused(boot(arbor.Config{AuthCookies: []string{bad}}), "flag "+bad)
	}
	for _, bad := range [][2]string{{"", "sso-jwt"}, {"bad name", "sso-jwt"}, {"corp_sso", ""}, {"corp_sso", "SSO-JWT"}, {"a,b", "x"}} {
		requireRefused(boot(arbor.Config{}, arbor.WithAuthCookie(bad[0], bad[1])), "option "+bad[0]+"="+bad[1])
	}
	requireRefused(boot(arbor.Config{AuthCookies: []string{"a=x"}}, arbor.WithAuthCookie("a", "y")), "a name under two schemes, flag and option")
	requireRefused(boot(arbor.Config{AuthCookies: []string{"a=x", "a=y"}}), "a name under two schemes, in the flags")
	requireRefused(boot(arbor.Config{}, arbor.WithAuthCookie("a", "x"), arbor.WithAuthCookie("a", "y")), "a name under two schemes, in the options")
	requireRefused(boot(arbor.Config{AuthCookies: []string{"a=x", "="}}), "a good one beside a bad one")
	require.NoError(t, boot(arbor.Config{AuthCookies: []string{"a=x"}}, arbor.WithAuthCookie("a", "x")), "the same cookie from both")
	require.NoError(t, boot(arbor.Config{AuthCookies: []string{"a=x", "b=x"}}, arbor.WithAuthCookie("c", "y")), "several")
	require.NoError(t, boot(arbor.Config{}))
}

// The cookie's value is a credential: a request that used it (a read, a
// write that opened a session, one refused, one with a bad value) leaves it
// in no span, no log record, no node event and no ledger.
func TestTheAuthCookieValueIsNeverRecorded(t *testing.T) {
	n := arbortest.New(t,
		arbortest.WithConfig(func(c *arbor.Config) {
			c.AuthCookies, c.PublicURL, c.Auth = []string{"corp_sso=sso-jwt", "alt_sso=sso-jwt"}, cookiePublic, "custom"
		}),
		arbortest.WithArborOptions(arbor.WithAuthenticator(cookieIdentities())))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(shopAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer")}}})
	n.PutIngress(app, catalog.Ingress{Name: "web", Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest}, Kind: catalog.IngressHTTP, Public: true})
	forged := "forged-cookie-value-77be"
	// a second declared cookie (a candidate that is never chosen) and a header
	// candidate: their values are credentials too
	alt, headerOnly := "alt-cookie-value-51d2", "header-candidate-value-9c40"

	same := map[string]string{"Cookie": "alt_sso=" + alt + "; corp_sso=" + cookieSecret, "Sec-Fetch-Site": "same-origin"}
	cross := map[string]string{"Cookie": "corp_sso=" + cookieSecret, "Sec-Fetch-Site": "cross-site"}
	do := func(method, path, body string, hdr map[string]string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		res, err := n.Server().Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	code, body := do(http.MethodGet, "/v1/me", "", same)
	require.Equal(t, http.StatusOK, code, body)
	require.Contains(t, body, `"ana"`)
	code, body = do(http.MethodPost, "/v1/apps/"+app+"/ingress/web/sessions", `{}`, same)
	require.Less(t, code, 300, "a session opened with only the cookie: %s", body)
	var opened struct {
		SessionID string `json:"session_id"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &opened))
	sid := opened.SessionID
	require.NotEmpty(t, sid, body)
	code, _ = do(http.MethodPost, "/v1/apps/"+app+"/ingress/web/sessions", `{}`, cross)
	require.Equal(t, http.StatusForbidden, code)
	code, _ = do(http.MethodGet, "/v1/me", "", map[string]string{"Cookie": "corp_sso=" + forged, "Authorization": "Bearer " + headerOnly})
	require.Equal(t, http.StatusUnauthorized, code, "a header nobody takes is refused, the cookie never stands in")
	code, _ = do(http.MethodGet, "/v1/me", "", map[string]string{"Cookie": "corp_sso=" + forged})
	require.Equal(t, http.StatusUnauthorized, code)
	code, _ = do(http.MethodGet, "/v1/me", "", map[string]string{"Cookie": "corp_sso=" + cookieSecret + "; corp_sso=" + forged})
	require.Equal(t, http.StatusBadRequest, code)

	require.NoError(t, n.App.Telemetry.ForceFlush(n.Ctx))
	store := n.App.Telemetry.Store()
	for _, v := range []string{cookieSecret, forged, alt, headerOnly} {
		for _, sp := range store.Spans(telemetry.Query{}) {
			raw, _ := json.Marshal(sp)
			assert.NotContains(t, string(raw), v, "span %s", sp.Name)
		}
		for _, l := range store.Logs(telemetry.Query{}) {
			raw, _ := json.Marshal(l)
			assert.NotContains(t, string(raw), v, "log %s", l.Body)
		}
		events, err := n.App.ReadNodeEvents.Do(domain.WithIdentity(n.Ctx, arbortest.Service), usecase.ReadNodeEventsQuery{Node: n.App.Cfg.NodeID, Limit: 1000})
		require.NoError(t, err)
		raw, _ := json.Marshal(events)
		assert.NotContains(t, string(raw), v, "node events")
		raw, _ = json.Marshal(n.Ledger(sid))
		assert.NotContains(t, string(raw), v, "the session's ledger")
	}
	assert.NotEmpty(t, store.Spans(telemetry.Query{}), "the scan had spans to read")
}
