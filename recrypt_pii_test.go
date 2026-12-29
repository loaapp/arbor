package arbor_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/piitest"
	"github.com/loaapp/arbor/usecase"
)

// A replaced digest key of the app's scope re-hashes the digest forms of the
// flagged control fields (content/recrypt/sqlplane/forms.go): the session's
// external id and the memory note's key are named again from the sealed texts
// beside them, so the opener's lookup by the text still finds them, and no row
// holds the text before or after.
func TestAReplacedDigestKeyRehashesTheFlaggedControlFields(t *testing.T) {
	const plant = "ann.lee@example.com"
	w := newRecryptWorld(t, arbortest.WithArborOptions(arbor.WithPIIDetector(piitest.NewMemory())))
	ctx := domain.WithIdentity(w.n.Ctx, arbortest.Service)
	res, err := w.n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: w.app, ExternalID: plant, Params: json.RawMessage(`{"campaign":"ashfall"}`)})
	require.NoError(t, err)
	sid := res.Session.ID
	put := func(path, body string) {
		t.Helper()
		req, err := http.NewRequestWithContext(w.n.Ctx, http.MethodPut, w.n.URL()+"/v1/apps/"+w.app+"/m/"+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+w.ops.Token)
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		require.Less(t, r.StatusCode, 300, "PUT %s: %s", path, b)
	}
	put("memory/notes/"+plant+"?session="+sid, `{"text":"prefers tea","scope":"session/all"}`)

	formOf := func() string {
		raw, err := w.n.App.Opened.Coord.GetSession(ctx, sid)
		require.NoError(t, err)
		require.True(t, domain.IsPIIForm(raw.ExternalID), raw.ExternalID)
		return raw.ExternalID
	}
	before := formOf()

	ans := w.recrypt(t, domain.RecryptCmd{Rotate: true, ReplaceDigestKey: true, Budget: 7})
	require.True(t, ans.Done)
	assert.Equal(t, 2, ans.Plan.Digest)

	assert.NotEqual(t, before, formOf(), "the form is named again by the new generation")
	found, err := w.n.App.Stores.Coord.FindSessions(ctx, domain.SessionFilter{App: w.app, ExternalID: plant})
	require.NoError(t, err)
	require.Len(t, found, 1, "the opener's lookup by the text still finds the session")
	assert.Equal(t, sid, found[0].ID)
	assert.Equal(t, plant, found[0].ExternalID)

	get := func() (int, string) {
		req, err := http.NewRequestWithContext(w.n.Ctx, http.MethodGet, w.n.URL()+"/v1/apps/"+w.app+"/m/memory/notes/"+plant+"?session="+sid, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+w.ops.Token)
		r, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	code, body := get()
	assert.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "prefers tea", "the note is found by the key's new digest")

	for table, rows := range w.dump(t) {
		for _, row := range rows {
			assert.NotContains(t, row, plant, "table %s holds the text", table)
		}
	}
	w.check(t)
}
