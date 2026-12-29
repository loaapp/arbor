package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A loopback node trusts a credential-less request from this machine as the
// operator, and only a request no browser made for another site and that
// was sent to a loopback name or the node's public host. These tests drive
// the whole edge: a hostile page's request (CSRF) and a rebound name
// (DNS rebinding) get no trust; the CLI, the console and the public host do.

const buildBody = `{"app":"care","entry":"app.ts","files":{"app.ts":"export default 1;"}}`

type localNode struct {
	e      *env
	builds *int
}

func newLocalNode(t *testing.T) localNode {
	t.Helper()
	e := newEnv(t)
	e.deps.Authentication = chainOf(auth.Builtin(auth.Local{TrustLoopback: true}), auth.Builtin(auth.None{}))
	n := 0
	e.deps.Build = buildFn(func(context.Context, usecase.BuildCmd) (usecase.BuildResult, error) {
		n++
		return usecase.BuildResult{OK: true}, nil
	})
	return localNode{e: e, builds: &n}
}

func fromLoopback(host string) []reqOpt {
	return []reqOpt{func(r *http.Request) { r.RemoteAddr = "127.0.0.1:50000"; r.Host = host }}
}

func (n localNode) subject(t *testing.T, host string, opts ...reqOpt) string {
	t.Helper()
	rec := do(t, n.e.handler(), http.MethodGet, "/v1/me", nil, append(fromLoopback(host), opts...)...)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	s, _ := decode(t, rec)["subject"].(string)
	return s
}

func TestACrossSitePostGetsNoLoopbackTrust(t *testing.T) {
	n := newLocalNode(t)
	for name, hdr := range map[string][]reqOpt{
		"fetch metadata": {header("Origin", "https://evil.example"), header("Sec-Fetch-Site", "cross-site")},
		"same-site":      {header("Origin", "http://localhost:3000"), header("Sec-Fetch-Site", "same-site")},
		"origin only":    {header("Origin", "https://evil.example")},
	} {
		opts := append(fromLoopback("127.0.0.1:8787"), header("Content-Type", "text/plain"))
		rec := do(t, n.e.handler(), http.MethodPost, "/v1/admin/build", buildBody, append(opts, hdr...)...)
		env := decodeErr(t, rec, http.StatusUnauthorized)
		assert.Equal(t, domain.CodeUnauthenticated, env.Code, name)
	}
	assert.Zero(t, *n.builds, "nothing was written")
}

func TestACrossSiteGetIsNotTheOperator(t *testing.T) {
	n := newLocalNode(t)
	assert.Equal(t, "anonymous", n.subject(t, "127.0.0.1:8787", header("Origin", "https://evil.example"), header("Sec-Fetch-Site", "cross-site")))
	assert.Equal(t, "anonymous", n.subject(t, "127.0.0.1:8787", header("Sec-Fetch-Site", "cross-site")))
	assert.Equal(t, "anonymous", n.subject(t, "127.0.0.1:8787", header("Sec-Fetch-Site", "same-site")))
	rec := do(t, n.e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/latest/manifest", nil,
		append(fromLoopback("127.0.0.1:8787"), header("Sec-Fetch-Site", "cross-site"))...)
	decodeErr(t, rec, http.StatusUnauthorized)
}

func TestARequestWithNoOriginOrFetchMetadataIsStillTheOperator(t *testing.T) {
	n := newLocalNode(t)
	assert.Equal(t, "local", n.subject(t, "127.0.0.1:8787"))
	rec := do(t, n.e.handler(), http.MethodPost, "/v1/admin/build", buildBody, append(fromLoopback("127.0.0.1:8787"), header("Content-Type", "application/json"))...)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, *n.builds)
}

func TestTheConsolesOwnOriginIsStillTheOperator(t *testing.T) {
	n := newLocalNode(t)
	same := []reqOpt{header("Origin", "http://127.0.0.1:8787"), header("Sec-Fetch-Site", "same-origin")}
	assert.Equal(t, "local", n.subject(t, "127.0.0.1:8787", same...))
	rec := do(t, n.e.handler(), http.MethodPost, "/v1/admin/build", buildBody, append(append(fromLoopback("127.0.0.1:8787"), same...), header("Content-Type", "application/json"))...)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "local", n.subject(t, "localhost:8787", header("Origin", "http://localhost:8787")), "an Origin that is the Host, without fetch metadata")
	assert.Equal(t, "local", n.subject(t, "127.0.0.1:8787", header("Sec-Fetch-Site", "none")), "a navigation the user typed")
}

func TestAHostThatIsNotLoopbackGetsNoTrust(t *testing.T) {
	n := newLocalNode(t)
	for _, host := range []string{"attacker.example", "attacker.example:8787", "127.0.0.1.attacker.example", "localhost.attacker.example:8787", ""} {
		assert.Equal(t, "anonymous", n.subject(t, host), "Host %q", host)
	}
	rec := do(t, n.e.handler(), http.MethodPost, "/v1/admin/build", buildBody, append(fromLoopback("attacker.example"), header("Content-Type", "application/json"))...)
	decodeErr(t, rec, http.StatusUnauthorized)
	assert.Zero(t, *n.builds)
}

func TestALoopbackNameOrThePublicHostIsTheOperator(t *testing.T) {
	n := newLocalNode(t)
	n.e.deps.PublicURL = "https://Node.Example:8443/"
	for _, host := range []string{"localhost:8787", "localhost", "LOCALHOST:1", "127.0.0.1:8787", "127.0.0.1", "[::1]:8787", "[::1]", "node.example:8443", "NODE.example:8443"} {
		assert.Equal(t, "local", n.subject(t, host), "Host %q", host)
	}
	assert.Equal(t, "anonymous", n.subject(t, "node.example:9999"), "the public URL's host with another port is another origin")
	assert.Equal(t, "anonymous", n.subject(t, "node.example"))

	m := newLocalNode(t)
	m.e.deps.PublicURL = "https://node.example"
	assert.Equal(t, "local", m.subject(t, "node.example"))
	assert.Equal(t, "local", m.subject(t, "node.example:443"))
}

func TestTheStaticTokenIsNotJudgedByOriginOrHost(t *testing.T) {
	e := newEnv(t)
	e.deps.Authentication = chainOf(auth.Builtin(auth.Local{Token: "s3cret", TrustLoopback: true}))
	rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, bearer("s3cret"),
		func(r *http.Request) { r.RemoteAddr = "10.0.0.7:1"; r.Host = "attacker.example" }, header("Sec-Fetch-Site", "cross-site"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "local", decode(t, rec)["subject"])
}
