package arbor_test

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	arbor "github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/usecase"
)

// The attach tool (docs/2026-12-26-design-attachments.md §8 "Producing"): an
// agent that made a file in its workspace exports it (ws_export: a blob of the
// session, which no participant may read), offers it with attach, and the
// reply that follows names it for the person to download. What it exported and
// did not attach stays the journal's.

// calledN is how many calls of a tool the request's window holds.
func calledN(req model.Request, tool string) int {
	n := 0
	for _, it := range req.Items {
		if it.Kind() == domain.ItemFunctionCall && it.Name == tool {
			n++
		}
	}
	return n
}

func TestAnAgentOffersAWorkspaceExportAndItsReplyCarriesIt(t *testing.T) {
	codingGitBin(t)
	var otherRef string
	respond := func(req model.Request) scripted.Reply {
		outs := toolOutputs([]model.Request{req})
		ref := func(i int) string { return artRE.FindString(outs["ws_export"][i]) }
		if arbortest.AnyUserTextContains(req, "try another") {
			if !scripted.CalledSinceUser(req, "attach") {
				return scripted.Calls(scripted.Call{Name: "attach", Args: map[string]any{"ref": otherRef, "name": "stolen.txt"}})
			}
			return scripted.Text("could not offer it")
		}
		switch {
		case calledN(req, "spawn") == 0:
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case calledN(req, "ws_write") == 0:
			return scripted.Calls(
				scripted.Call{Name: "ws_write", Args: map[string]any{"workspace": "repo", "path": "report.csv", "content": "a,b\n1,2\n"}},
			)
		case calledN(req, "ws_export") == 0:
			return scripted.Calls(scripted.Call{Name: "ws_export", Args: map[string]any{"workspace": "repo", "path": "report.csv"}})
		case calledN(req, "ws_export") == 1:
			return scripted.Calls(scripted.Call{Name: "ws_export", Args: map[string]any{"workspace": "repo", "path": "index.html"}})
		case calledN(req, "attach") == 0:
			// the model offers the first export, twice (a retried call names the same ref)
			return scripted.Calls(
				scripted.Call{Name: "attach", Args: map[string]any{"ref": ref(0), "name": "report.csv"}},
				scripted.Call{Name: "attach", Args: map[string]any{"ref": ref(0), "name": "report.csv"}},
			)
		}
		return scripted.Text("here is your report")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	n := arbortest.New(t, arbortest.WithResponder(respond),
		arbortest.WithConfig(func(c *arbor.Config) { c.CodingHome, c.CodingSandbox = home, []string{"none"} }))
	remote := codingWebRemote(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(designApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience("player")}}}.
		WithSection(codingmod.Name, json.RawMessage(`{"sandbox":"none","repo":{"app":{"url":`+strconv.Quote(remote)+`}}}`)))
	ana := n.Identity("ana", "player")
	ses := n.OpenAs(ana, app, nil)
	sid := ses.Session.ID
	ctx := ana.Context(n.Ctx)
	c, err := n.App.Callers.Session(ctx, sid)
	require.NoError(t, err)
	fixer, err := n.App.Roots.OpenRoot(ctx, c, "fixer", domain.ActionPost)
	require.NoError(t, err)
	post := func(text string) {
		payload, _ := json.Marshal(map[string]any{"text": text})
		_, err := n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: fixer.Agent.ID, Payload: payload})
		require.NoError(t, err)
		n.Kick()
	}
	replies := func(k int) {
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, fixer.Agent.ID)) >= k })
	}
	// a blob of another session, which no offer of this one may reach
	other := n.OpenAs(ana, app, nil)
	foreign, err := n.App.Blobs.Artifacts.Put(n.Ctx, other.Session.ID, "text/plain", []byte("not yours"), "someone", n.Clock.Now())
	require.NoError(t, err)
	otherRef = foreign.Ref

	post("make me a report")
	replies(1)
	n.WaitQuiet(sid)

	outs := toolOutputs(n.Model.Requests())
	require.Len(t, outs["ws_export"], 2, "%v", outs)
	offered, unoffered := artRE.FindString(outs["ws_export"][0]), artRE.FindString(outs["ws_export"][1])
	require.NotEmpty(t, offered)
	require.NotEmpty(t, unoffered)
	require.NotEqual(t, offered, unoffered)
	require.Len(t, outs["attach"], 2, "%v", outs)
	assert.Contains(t, outs["attach"][0], `"offered":true`)

	// the reply's outbox entry names the one file, once
	var atts []domain.OfferedAttachment
	for _, e := range n.Outbox(sid, ana) {
		if e.Kind != "reply" {
			continue
		}
		var p struct {
			Text        string                     `json:"text"`
			Attachments []domain.OfferedAttachment `json:"attachments"`
		}
		require.NoError(t, json.Unmarshal(e.Payload, &p))
		if p.Text == "here is your report" {
			atts = p.Attachments
		}
	}
	require.Len(t, atts, 1, "the reply names the offered file once")
	assert.Equal(t, domain.OfferedAttachment{Ref: offered, Name: "report.csv", Mime: atts[0].Mime, Bytes: 8}, atts[0])

	// the person downloads it, with the name the entry gave; the export nobody offered is the journal's
	base := "/v1/apps/" + app + "/sessions/" + sid + "/artifacts/"
	code, body := arbortest.HTTPGet(t, n, base+offered+"?name=report.csv", ana.Token)
	assert.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, "a,b\n1,2\n", body)
	code, body = arbortest.HTTPGet(t, n, base+unoffered, ana.Token)
	assert.Equal(t, http.StatusForbidden, code, body)

	// a later turn: another session's blob is refused, and the reply names nothing
	post("try another")
	replies(2)
	n.WaitQuiet(sid)
	outs = toolOutputs(n.Model.Requests())
	require.Len(t, outs["attach"], 3, "%v", outs)
	assert.NotContains(t, outs["attach"][2], `"offered":true`)
	assert.True(t, strings.Contains(outs["attach"][2], "not found") || strings.Contains(outs["attach"][2], foreign.Ref), outs["attach"][2])
	for _, e := range n.Outbox(sid, ana) {
		assert.NotContains(t, string(e.Payload), "stolen.txt")
	}
	got, err := n.App.Blobs.Artifacts.Stat(n.Ctx, other.Session.ID, otherRef)
	require.NoError(t, err)
	assert.False(t, got.Offered, "the other session's blob was never offered")
}
