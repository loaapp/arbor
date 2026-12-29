package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recryptServer answers the recrypt routes with the bodies it is given, by
// "METHOD path", and records the requests.
func recryptServer(t *testing.T, answers map[string]string) (*httptest.Server, *[]string, *[]string) {
	t.Helper()
	var reqs, bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r.Method+" "+r.URL.RequestURI())
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		body, ok := answers[r.Method+" "+r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"code":"not_found.route","reason":"no such route"}`
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &reqs, &bodies
}

func runRecrypt(t *testing.T, cfg *cliConfig, args ...string) (string, error) {
	t.Helper()
	return runCheckAdmin(t, cfg, "", append([]string{"recrypt"}, args...)...)
}

const recryptDone = `{"scope":{"app":"care","partition":"acme"},"plan":{"version":2,"digest":1},"phase":"done","done":true,"read":9,"changed":4,"swept":0,"totals":{"kernel":{"read":9,"changed":4}}}`

// `arbor admin recrypt run` posts the scope and what to make, and prints the
// job's totals when it is done.
func TestAdminRecryptRun(t *testing.T) {
	srv, reqs, bodies := recryptServer(t, map[string]string{"POST /v1/admin/recrypt": recryptDone})
	cfg := &cliConfig{Server: srv.URL}

	out, err := runRecrypt(t, cfg, "run", "--app", "care", "--partition", "acme", "--rotate", "--budget", "50")
	require.NoError(t, err)
	assert.Equal(t, []string{"POST /v1/admin/recrypt"}, *reqs)
	var body map[string]any
	require.NoError(t, json.Unmarshal([]byte((*bodies)[0]), &body))
	assert.Equal(t, "care", body["app"])
	assert.Equal(t, "acme", body["partition"])
	assert.Equal(t, true, body["rotate"])
	assert.EqualValues(t, 50, body["budget"])
	assert.Contains(t, out, "care/acme")
	assert.Contains(t, out, "done")
	assert.Contains(t, out, "kernel")

	out, err = runRecrypt(t, cfg, "run", "--app", "care", "--json")
	require.NoError(t, err)
	var ans map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &ans), out)
	assert.Equal(t, true, ans["done"], "--json prints the route's body")
}

// A job that waits for the other nodes' key caches is left at that point with
// --no-wait, and the first call alone carries the rotation: a call again
// resumes it.
func TestAdminRecryptRunNoWait(t *testing.T) {
	srv, reqs, _ := recryptServer(t, map[string]string{"POST /v1/admin/recrypt": `{"scope":{"app":"care"},"plan":{"version":2,"digest":1},"phase":"settle","done":false,"until":"2026-12-29T10:00:00Z","read":0,"changed":0,"swept":0}`})
	out, err := runRecrypt(t, &cliConfig{Server: srv.URL}, "run", "--app", "care", "--rotate", "--no-wait")
	require.NoError(t, err)
	assert.Len(t, *reqs, 1, "it does not call again while the job waits")
	assert.Contains(t, out, "waiting")
	assert.Contains(t, out, "2026-12-29T10:00:00Z")
}

// A replaced digest key renames every ref of the scope: no request without
// --yes.
func TestAdminRecryptReplaceNeedsYes(t *testing.T) {
	srv, reqs, bodies := recryptServer(t, map[string]string{"POST /v1/admin/recrypt": recryptDone})
	_, err := runRecrypt(t, &cliConfig{Server: srv.URL}, "replace-digest-key", "--app", "care")
	require.Error(t, err)
	assert.Equal(t, 2, ExitCode(err))
	assert.Empty(t, *reqs, "the refusal is made before any request")

	_, err = runRecrypt(t, &cliConfig{Server: srv.URL}, "replace-digest-key", "--app", "care", "--yes")
	require.NoError(t, err)
	assert.Len(t, *reqs, 1)
	assert.Contains(t, (*bodies)[0], `"replace_digest_key":true`)
}

func TestAdminRecryptStatus(t *testing.T) {
	srv, reqs, _ := recryptServer(t, map[string]string{"GET /v1/admin/recrypt": `{"scope":{"app":"care","partition":"acme"},"keys":{"version":2,"digest":1},"held":{"versions":{"1":0,"2":7},"digests":{"1":3}}}`})
	out, err := runRecrypt(t, &cliConfig{Server: srv.URL}, "status", "--app", "care", "--partition", "acme")
	require.NoError(t, err)
	assert.Equal(t, []string{"GET /v1/admin/recrypt?app=care&partition=acme"}, *reqs)
	assert.Contains(t, out, "sealed under version 2: 7")
	assert.Contains(t, out, "named by generation 1: 3 blobs")
}

// Retiring a key is destroying it: it takes --yes, and says which.
func TestAdminRecryptRetire(t *testing.T) {
	srv, reqs, bodies := recryptServer(t, map[string]string{"POST /v1/admin/recrypt/retire": `{}`})
	cfg := &cliConfig{Server: srv.URL}

	_, err := runRecrypt(t, cfg, "retire", "--app", "care", "--version", "1")
	require.Error(t, err)
	assert.Equal(t, 2, ExitCode(err))
	assert.Empty(t, *reqs)

	out, err := runRecrypt(t, cfg, "retire", "--app", "care", "--partition", "acme", "--version", "1", "--yes")
	require.NoError(t, err)
	assert.Equal(t, []string{"POST /v1/admin/recrypt/retire"}, *reqs)
	assert.True(t, strings.Contains((*bodies)[0], `"version":1`), (*bodies)[0])
	assert.Contains(t, out, "retired")
	_ = context.Background
}
