package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// seedAttachmentSession is seedUploadSession with a pinned manifest whose
// root declares what it accepts ("" declares none).
func (e *env) seedAttachmentSession(t *testing.T, id, accepts string, grants ...domain.Grant) {
	t.Helper()
	def := `{"modules":{}}`
	if accepts != "" {
		def = `{"modules":{},"accepts":` + accepts + `}`
	}
	ses := domain.Session{ID: id, Definition: domain.Definition{App: "demo", Release: "1.0.0", Params: json.RawMessage(`{"may":{"uploader":["session.upload"]}}`),
		Manifest: json.RawMessage(`{"app":"demo","roots":["root"],"session":{"exposed":["root"]},"agents":{"root":` + def + `}}`)}, Status: domain.SessionRunning, Grants: grants, CreatedAt: t0,
		Participants: []domain.Participant{{ID: "p-alice", Role: "uploader", Subject: "alice", Audience: domain.AudienceCustomer, JoinedAt: t0}}}
	agent := domain.Agent{ID: id + "-a1", SessionID: id, DefinitionURN: "demo:root:1", Status: domain.AgentRunning, CreatedAt: t0, Modules: exposedRoot}
	require.NoError(t, e.coord.CreateSession(ctx, ses, []domain.Agent{agent}, nil, nil))
}

// A user message may carry attachments of its session (payload.attachments:
// {ref, name, mime?}): each must name a blob the caller may read in the
// session's artifact store, else the post is not_found.artifact and nothing
// lands, and the actor must declare that it accepts them
// (req.invalid.attachments otherwise); a good one is stored with the typed
// list. A list that is not of {ref, name} entries is refused as invalid.
func TestUserMessageCarriesAttachments(t *testing.T) {
	e := newEnv(t)
	e.seedAttachmentSession(t, "s1", `{"types":["text/*"]}`, grant("alice", domain.ActionPost, domain.ActionRead))
	e.seedAttachmentSession(t, "s2", `{"types":["text/*"]}`, grant("alice", domain.ActionPost, domain.ActionRead))
	e.seedAttachmentSession(t, "s3", "", grant("alice", domain.ActionPost, domain.ActionRead))
	e.deps.PostMessage = usecase.PostMessage{Coord: e.coord, Artifacts: e.arts, Clock: e.clock, IDs: memory.NewIDGen("m")}
	h := e.handler()
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)

	mine, err := e.arts.Put(ctx, "s1", "text/plain", []byte("the brief"), "alice", t0)
	require.NoError(t, err)
	theirs, err := e.arts.Put(ctx, "s2", "text/plain", []byte("another session's"), "alice", t0)
	require.NoError(t, err)
	post := func(session string, attachments any) *http.Response {
		rec := do(t, h, http.MethodPost, "/v1/apps/demo/sessions/"+session+"/agents/"+session+"-a1/messages",
			map[string]any{"kind": "user_msg", "payload": map[string]any{"text": "read this", "attachments": attachments}}, bearer(tok))
		return rec.Result()
	}
	entry := func(ref string) map[string]string { return map[string]string{"ref": ref, "name": "brief.txt"} }
	code := func(res *http.Response) string {
		var env struct{ Code string }
		require.NoError(t, json.NewDecoder(res.Body).Decode(&env))
		return env.Code
	}

	for name, refs := range map[string]any{
		"unknown ref":              []any{entry("art_nope")},
		"another session's":        []any{entry(theirs.Ref)},
		"one good and one unknown": []any{entry(mine.Ref), entry("art_nope")},
	} {
		res := post("s1", refs)
		assert.Equal(t, http.StatusNotFound, res.StatusCode, name)
		assert.Equal(t, "not_found.artifact", code(res), name)
	}
	for name, refs := range map[string]any{"not a list": "art_x", "refs as strings": []string{mine.Ref}, "no name": []any{map[string]string{"ref": mine.Ref}}, "an empty ref": []any{entry("")}} {
		res := post("s1", refs)
		assert.Equal(t, http.StatusBadRequest, res.StatusCode, name)
		assert.Equal(t, "req.invalid.params", code(res), name)
	}
	res := post("s3", []any{entry(mine.Ref)})
	assert.Equal(t, http.StatusBadRequest, res.StatusCode, "an actor that declares none")
	assert.Equal(t, "req.invalid.attachments", code(res))
	due, err := e.coord.PeekDue(ctx, "s1-a1", t0)
	require.NoError(t, err)
	assert.Empty(t, due, "a refused post lands nothing")

	res = post("s1", []any{entry(mine.Ref)})
	require.Equal(t, http.StatusAccepted, res.StatusCode)
	due, err = e.coord.PeekDue(ctx, "s1-a1", t0)
	require.NoError(t, err)
	require.Len(t, due, 1)
	var payload struct {
		Text        string              `json:"text"`
		Attachments []domain.Attachment `json:"attachments"`
	}
	require.NoError(t, json.Unmarshal(due[0].Payload, &payload))
	assert.Equal(t, "read this", payload.Text)
	assert.Equal(t, []domain.Attachment{{Ref: mine.Ref, Name: "brief.txt"}}, payload.Attachments, "stored with the typed list")
}

// The upload route answers the sniff and the ceiling list as 400
// req.invalid.attachment_type, and stores nothing.
func TestUploadRefusesATypeTheBytesContradictAndOneOutsideTheCeiling(t *testing.T) {
	e := newEnv(t)
	e.seedUploadSession(t, "s1", grant("alice", domain.ActionPost, domain.ActionRead))
	h := e.handler()
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)
	up := func(ct string, body []byte) *http.Response {
		return do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/artifacts", body, bearer(tok), header("Content-Type", ct)).Result()
	}
	for name, c := range map[string]struct {
		ct   string
		body []byte
	}{
		"text declared as a png":  {"image/png", []byte("not a png")},
		"svg is off the ceiling":  {"image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)},
		"html is off the ceiling": {"text/html", []byte("<p>hi</p>")},
	} {
		res := up(c.ct, c.body)
		assert.Equal(t, http.StatusBadRequest, res.StatusCode, name)
		var env struct{ Code string }
		require.NoError(t, json.NewDecoder(res.Body).Decode(&env))
		assert.Equal(t, "req.invalid.attachment_type", env.Code, name)
	}
	list, err := e.arts.List(ctx, "s1")
	require.NoError(t, err)
	assert.Empty(t, list)
	assert.Equal(t, http.StatusCreated, up("application/json", []byte(`{"a":1}`)).StatusCode)
}
