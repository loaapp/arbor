package arbor_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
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

// An image that comes in with a message, goes into the workspace, and one the
// workspace's browser takes, are both a session's files; a later turn reads both
// (docs/2026-12-26-design-attachments.md §8, wave A5): the owner's case, "make
// my website look like this".

// solid is a real PNG of one colour.
func solid(c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for x := 0; x < 4; x++ {
		for y := 0; y < 4; y++ {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// shotBrowser is a browser runtime that runs nothing and answers a screenshot
// with a picture, as playwright-mcp answers with an image content.
type shotBrowser struct{ shot []byte }

func (shotBrowser) Argv() []string         { return []string{"/opt/node", "/opt/pw/cli.js"} }
func (shotBrowser) Readable() []string     { return nil }
func (shotBrowser) Writable() []string     { return nil }
func (shotBrowser) Env() map[string]string { return nil }
func (b shotBrowser) Connect(context.Context, *exec.Cmd) (codingmod.BrowserSession, error) {
	return shotSession{b.shot}, nil
}

type shotSession struct{ shot []byte }

func (s shotSession) Call(_ context.Context, tool string, _ json.RawMessage) (codingmod.BrowserResult, error) {
	if tool == "browser_take_screenshot" {
		return codingmod.BrowserResult{Text: "took a screenshot", Images: []codingmod.BrowserImage{{MIME: "image/png", Data: s.shot}}}, nil
	}
	return codingmod.BrowserResult{Text: "- heading \"Counter\""}, nil
}
func (shotSession) Close() error { return nil }

const designApp = `
import { agent, bundle, workspace } from '@arbor/sdk';

const fixer = agent('fixer', { instructions: 'You build pages to match a design.' })
  .accepts({ types: ['image/png'] })
  .artifacts(['note'])
  .subagents(workspace);

export default bundle({ app: 'design-e2e', roots: [fixer], session: { exposed: [fixer] }, uses: { coding: {}, artifacts: { kinds: { note: {} } } } });
`

var artRE = regexp.MustCompile(`art_[0-9a-f]{64}`)

// dataImages are the bytes of every image a request carries in a tool's result.
func dataImages(t *testing.T, req model.Request) [][]byte {
	t.Helper()
	var out [][]byte
	for _, it := range req.Items {
		parts, ok := it.OutputImages()
		if !ok {
			continue
		}
		for _, p := range parts {
			if p.Type != domain.PartInputImage {
				continue
			}
			var url string
			require.NoError(t, json.Unmarshal(p.Image, &url))
			_, b64, found := strings.Cut(url, ",")
			require.True(t, found, url)
			raw, err := base64.StdEncoding.DecodeString(b64)
			require.NoError(t, err)
			out = append(out, raw)
		}
	}
	return out
}

func TestCodingAPictureGoesIntoTheWorkspaceAndABrowserShotComesBackToRead(t *testing.T) {
	codingGitBin(t)
	target := solid(color.RGBA{R: 200, G: 30, B: 30, A: 255})
	shot := solid(color.RGBA{R: 30, G: 30, B: 200, A: 255})
	var (
		mu        sync.Mutex
		targetRef string
	)
	respond := func(req model.Request) scripted.Reply {
		mu.Lock()
		ref := targetRef
		mu.Unlock()
		switch {
		case !scripted.CalledSinceUser(req, "spawn") && !scripted.CalledSinceUser(req, "read"):
			if arbortest.AnyUserTextContains(req, "compare them") {
				break
			}
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_import") && !arbortest.AnyUserTextContains(req, "compare them"):
			return scripted.Calls(scripted.Call{Name: "ws_import", Args: map[string]any{"workspace": "repo", "ref": ref, "path": "design/target.png"}})
		case !scripted.CalledSinceUser(req, "ws_browser_navigate") && !arbortest.AnyUserTextContains(req, "compare them"):
			return scripted.Calls(scripted.Call{Name: "ws_browser_navigate", Args: map[string]any{"url": "http://localhost:1/"}})
		case !scripted.CalledSinceUser(req, "ws_browser_screenshot") && !arbortest.AnyUserTextContains(req, "compare them"):
			return scripted.Calls(scripted.Call{Name: "ws_browser_screenshot", Args: map[string]any{}})
		case !arbortest.AnyUserTextContains(req, "compare them"):
			return scripted.Text("built the page and took a screenshot")
		}
		// the second turn: read the design, then the screenshot of the earlier turn
		shotRef := artRE.FindString(lastOutput(req, "ws_browser_screenshot"))
		calls := 0
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCall && it.Name == "read" {
				calls++
			}
		}
		switch {
		case calls == 0:
			return scripted.Calls(scripted.Call{Name: "read", Args: map[string]any{"ref": ref}})
		case calls == 1 && shotRef != "":
			return scripted.Calls(scripted.Call{Name: "read", Args: map[string]any{"ref": shotRef}})
		}
		return scripted.Text("compared both")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	n := arbortest.New(t, arbortest.WithResponder(respond),
		arbortest.WithConfig(func(c *arbor.Config) { c.CodingHome, c.CodingSandbox = home, []string{"none"} }),
		arbortest.WithArborOptions(arbor.WithCodingBrowser(shotBrowser{shot: shot})))
	remote := codingWebRemote(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(designApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}}.
		WithSection(codingmod.Name, json.RawMessage(`{"sandbox":"none","browser":"on","repo":{"app":{"url":`+strconv.Quote(remote)+`}}}`)))
	cust := n.Identity("ops", domain.AudienceEmployee)
	ses := n.OpenAs(cust, app, nil)
	sid := ses.Session.ID
	ctx := cust.Context(n.Ctx)
	c, err := n.App.Callers.Session(ctx, sid)
	require.NoError(t, err)
	fixer, err := n.App.Roots.OpenRoot(ctx, c, "fixer", domain.ActionPost)
	require.NoError(t, err)

	// turn one: a person sends the design and asks for the page
	art, err := n.App.Blobs.Put(ctx, c, "image/png", target)
	require.NoError(t, err)
	mu.Lock()
	targetRef = art.Ref
	mu.Unlock()
	post := func(text string, atts ...map[string]string) {
		payload, _ := json.Marshal(map[string]any{"text": text, "attachments": atts})
		_, err := n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: fixer.Agent.ID, Payload: payload})
		require.NoError(t, err)
		n.Kick()
	}
	replies := func(k int) {
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, fixer.Agent.ID)) >= k })
	}
	post("make my website look like this", map[string]string{"ref": art.Ref, "name": "design.png"})
	replies(1)
	n.WaitQuiet(sid)

	outs := toolOutputs(n.Model.Requests())
	require.Len(t, outs["ws_import"], 1, "%v", outs)
	assert.Contains(t, outs["ws_import"][0], "imported "+art.Ref+" as design/target.png")
	require.Len(t, outs["ws_browser_screenshot"], 1, "%v", outs)
	shotRef := artRE.FindString(outs["ws_browser_screenshot"][0])
	require.NotEmpty(t, shotRef, outs["ws_browser_screenshot"][0])
	assert.NotEqual(t, art.Ref, shotRef)

	// the tree holds the design's bytes exactly
	rows, err := n.App.Coding.Store().List(context.Background(), sid)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	got, err := os.ReadFile(filepath.Join(rows[0].Clone, "design", "target.png"))
	require.NoError(t, err)
	assert.Equal(t, target, got)
	// the screenshot is a blob of the session
	held, err := n.App.Blobs.Artifacts.List(context.Background(), sid)
	require.NoError(t, err)
	refs := map[string]bool{}
	for _, a := range held {
		refs[a.Ref] = true
	}
	assert.True(t, refs[shotRef], "the screenshot is a blob of the session")

	// turn two, later: read both; one request holds both pictures
	post("now compare them")
	replies(2)
	n.WaitQuiet(sid)
	reqs := n.Model.Requests()
	last := reqs[len(reqs)-1]
	imgs := dataImages(t, last)
	require.Len(t, imgs, 2, "%v", toolOutputs(reqs))
	assert.ElementsMatch(t, [][]byte{target, shot}, imgs, "both pictures, byte for byte, in one request")
}
