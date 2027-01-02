package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An actor's offer (ArtifactStore.Offer, docs/2026-12-26-design-attachments.md
// §8) is the one way a participant downloads what an agent made; an agent's
// blob no one offered stays the journal's, refused as it always was.
func TestAnOfferedBlobIsReadableByAParticipantAndAnUnofferedOneIsNot(t *testing.T) {
	e := newEnv(t)
	e.seedUploadSession(t, "s1", grant("alice", domain.ActionPost, domain.ActionRead))
	h := e.handler()
	alice := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)

	report, err := e.arts.Put(ctx, "s1", "text/csv", []byte("a,b\n1,2\n"), "s1-a1", t0)
	require.NoError(t, err)
	hidden, err := e.arts.Put(ctx, "s1", "text/csv", []byte("the agent's scratch"), "s1-a1", t0)
	require.NoError(t, err)

	rec := do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/artifacts/"+report.Ref, nil, bearer(alice))
	env := decodeErr(t, rec, http.StatusForbidden)
	assert.Equal(t, domain.CodeForbidden, env.Code, "an agent's blob no one offered")

	require.NoError(t, e.arts.Offer(ctx, "s1", report.Ref))
	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/artifacts/"+report.Ref, nil, bearer(alice))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "a,b\n1,2\n", rec.Body.String())

	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/artifacts/"+hidden.Ref, nil, bearer(alice))
	decodeErr(t, rec, http.StatusForbidden)

	// an offer is for the session's readers: a token with no grant on the session is refused still
	bob := e.token(t, "bob", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)
	rec = do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/artifacts/"+report.Ref, nil, bearer(bob))
	decodeErr(t, rec, http.StatusForbidden)
}

// §7: every download says nosniff and carries a CSP that runs nothing; a type
// off the safe inline list (a raster image) is an attachment, whatever a
// blob's bytes say it is, and a filename the caller names is sanitised into
// the disposition.
func TestTheDownloadHeaders(t *testing.T) {
	e := newEnv(t)
	e.seedUploadSession(t, "s1", grant("alice", domain.ActionPost, domain.ActionRead))
	h := e.handler()
	alice := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)
	put := func(mime string, data string) string {
		a, err := e.arts.Put(ctx, "s1", mime, []byte(data), "alice", t0)
		require.NoError(t, err)
		return a.Ref
	}
	get := func(ref, query string) http.Header {
		rec := do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/artifacts/"+ref+query, nil, bearer(alice))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return rec.Header()
	}
	const csp = "default-src 'none'; sandbox"

	t.Run("svg", func(t *testing.T) {
		hd := get(put("image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), "")
		assert.Equal(t, "nosniff", hd.Get("X-Content-Type-Options"))
		assert.Equal(t, "attachment", hd.Get("Content-Disposition"), "an SVG is a download, never rendered in the node's origin")
		assert.Equal(t, csp, hd.Get("Content-Security-Policy"))
		assert.Equal(t, "image/svg+xml", hd.Get("Content-Type"))
	})
	t.Run("html", func(t *testing.T) {
		hd := get(put("text/html", `<script>alert(1)</script>`), "")
		assert.Equal(t, "nosniff", hd.Get("X-Content-Type-Options"))
		assert.Equal(t, "attachment", hd.Get("Content-Disposition"))
		assert.Equal(t, csp, hd.Get("Content-Security-Policy"))
		assert.Equal(t, "text/html", hd.Get("Content-Type"))
	})
	t.Run("png", func(t *testing.T) {
		hd := get(put("image/png", "\x89PNG\r\n\x1a\n-png-"), "")
		assert.Equal(t, "nosniff", hd.Get("X-Content-Type-Options"))
		assert.Equal(t, "inline", hd.Get("Content-Disposition"), "a raster image is the one type shown in place")
		assert.Equal(t, csp, hd.Get("Content-Security-Policy"))
		assert.Equal(t, "image/png", hd.Get("Content-Type"))
	})
	t.Run("a pdf and text are downloads", func(t *testing.T) {
		for _, c := range []struct{ mime, data string }{{"application/pdf", "%PDF-1.7 x"}, {"text/plain", "hello"}, {"application/json", "{}"}} {
			hd := get(put(c.mime, c.data), "")
			assert.Equal(t, "attachment", hd.Get("Content-Disposition"), c.mime)
			assert.Equal(t, "nosniff", hd.Get("X-Content-Type-Options"), c.mime)
			assert.Equal(t, csp, hd.Get("Content-Security-Policy"), c.mime)
		}
	})
	t.Run("a name", func(t *testing.T) {
		ref := put("text/csv", "a,b")
		assert.Equal(t, `attachment; filename=report.csv`, get(ref, "?name=report.csv").Get("Content-Disposition"))
		assert.Equal(t, `attachment; filename="my report.csv"`, get(ref, "?name=my%20report.csv").Get("Content-Disposition"))
		assert.Equal(t, `attachment; filename=passwd`, get(ref, "?name=..%2F..%2Fetc%2Fpasswd").Get("Content-Disposition"), "no path")
		assert.Equal(t, `attachment`, get(ref, "?name=%00%0d%0a").Get("Content-Disposition"), "control characters leave no name")
		cd := get(ref, "?name=r%C3%A9sum%C3%A9.csv").Get("Content-Disposition")
		assert.True(t, strings.HasPrefix(cd, "attachment; filename*=utf-8''"), cd)
		assert.Equal(t, `inline; filename=shot.png`, get(put("image/png", "\x89PNG-2"), "?name=shot.png").Get("Content-Disposition"))
	})
}
