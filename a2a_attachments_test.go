package arbor_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/scannertest"
)

// Files over Agent2Agent (docs/2026-12-26-design-attachments.md §9.1, wave A6): a FilePart in
// is adopted as a blob of the session through the checks of an upload (the sniff, the ceiling, the
// root's declaration, the session's bytes, the scanners); a url part is fetched only where
// attachments.fetch_urls is on, through the egress guard; a file an actor offered leaves as a
// FilePart, its bytes when they are small, else a url to the download route.

// filesAppTS is a desk whose task root accepts PNG and plain text up to 2 KiB and answers every
// message with what it got and two files it made: one small, one past what a part carries inline.
const filesAppTS = `import { a2a, actor, bundle } from '@arbor/sdk';

const front = actor('front', { state: {} }).participants(['customer']).receive(() => {});
const order = actor('order', { state: {} })
  .accepts({ types: ['image/png', 'text/plain'], maxBytes: 2048 })
  .a2aTask()
  .receive(async (ctx, batch) => {
    for (const m of batch) {
      if (m.type !== 'user_msg' || ctx.task.state !== 'working') continue;
      const b = m.body as { attachments?: { name: string; mime?: string }[] };
      const got = (b.attachments ?? []).map((a) => a.name + ':' + (a.mime ?? '')).join(',');
      const small = await ctx.attach('a,b\n1,2\n', { name: 'small.csv', mime: 'text/csv' });
      const big = await ctx.attach('x'.repeat(300 * 1024), { name: 'big.txt' });
      await ctx.task.complete([{ text: 'got ' + got }, { attachments: [small], name: 'small' }, { attachments: [big], name: 'big' }]);
    }
  });
const shop = a2a({ context: front, task: order });

export default bundle({
  app: 'files',
  roots: [...shop.roots],
  session: { roles: { customer: { max: 1, principal: true, may: ['session.upload'] } }, exposed: [...shop.exposed] },
});
`

// pixelPNG is a 1 x 1 PNG.
var pixelPNG = func() []byte {
	b, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	if err != nil {
		panic(err)
	}
	return b
}()

// fileTransport is the node's outbound HTTP for a test: each request goes to handle, and is kept.
type fileTransport struct {
	mu     sync.Mutex
	reqs   []*http.Request
	handle func(*http.Request) (*http.Response, error)
}

func (f *fileTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r)
	f.mu.Unlock()
	return f.handle(r)
}

func (f *fileTransport) urls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.reqs {
		out = append(out, r.URL.String())
	}
	return out
}

func (f *fileTransport) request(i int) *http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reqs[i]
}

// nameDNS resolves internal.example.test to a private address and every other name to a public one.
type nameDNS struct{}

func (nameDNS) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if strings.HasPrefix(host, "internal.") {
		return []net.IPAddr{{IP: net.ParseIP("10.0.0.5")}}, nil
	}
	return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
}

// endless is a body that never ends: it hands out x's and counts how many it gave.
type endless struct {
	mu   sync.Mutex
	gave int
}

func (e *endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	e.mu.Lock()
	e.gave += len(p)
	e.mu.Unlock()
	return len(p), nil
}
func (e *endless) Close() error { return nil }
func (e *endless) total() int   { e.mu.Lock(); defer e.mu.Unlock(); return e.gave }

func okFile(r *http.Request, mime string, body io.Reader) (*http.Response, error) {
	h := http.Header{}
	h.Set("Content-Type", mime)
	return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(body), Request: r}, nil
}

// filesNode boots a node with the files app behind an a2a ingress.
func filesNode(t *testing.T, fetchURLs bool, opts ...arbortest.Option) (*arbortest.Node, string) {
	t.Helper()
	n := arbortest.New(t, opts...)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(filesAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer")}},
		Attachments: &domain.AttachmentSettings{FetchURLs: fetchURLs}})
	n.PutIngress(app, catalog.Ingress{Name: "agents", Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest}, Kind: catalog.IngressA2A, Public: true})
	return n, app
}

// filePart is a FilePart of raw bytes.
func rawPart(name, mime string, data []byte) map[string]any {
	return map[string]any{"raw": base64.StdEncoding.EncodeToString(data), "filename": name, "mediaType": mime}
}

func urlPart(name, mime, u string) map[string]any {
	return map[string]any{"url": u, "filename": name, "mediaType": mime}
}

func withParts(id string, parts ...any) map[string]any {
	return map[string]any{"message": map[string]any{"messageId": id, "role": "ROLE_USER", "parts": parts}}
}

// inContext is msg's message addressed to an open context.
func inContext(msg map[string]any, contextID string) map[string]any {
	msg["message"].(map[string]any)["contextId"] = contextID
	return msg
}

// fileTask is a task as a client reads it, its parts as they came.
type fileTask struct {
	ID        string `json:"id"`
	ContextID string `json:"contextId"`
	Status    struct {
		State string `json:"state"`
	} `json:"status"`
	Artifacts []struct {
		ArtifactID string           `json:"artifactId"`
		Parts      []map[string]any `json:"parts"`
	} `json:"artifacts"`
	History []struct {
		Role  string           `json:"role"`
		Parts []map[string]any `json:"parts"`
	} `json:"history"`
}

func (c *a2aClient) sendFiles(params map[string]any) fileTask {
	c.t.Helper()
	var res struct {
		Task *fileTask `json:"task"`
	}
	c.must("SendMessage", params, &res)
	require.NotNil(c.t, res.Task)
	return *res.Task
}

func (ft fileTask) artifact(id string) []map[string]any {
	for _, a := range ft.Artifacts {
		if a.ArtifactID == id {
			return a.Parts
		}
	}
	return nil
}

// The card's input modes say what the task root accepts; the reference client walks a message with
// a file in (raw, adopted as a blob under the name and type it gave) and reads the files the actor
// made out: the small one as raw bytes, the big one as a url the client's own token downloads.
func TestA2AFilePartsInAndOut(t *testing.T) {
	n, app := filesNode(t, false)
	code, body := a2aRequest(t, n, http.MethodGet, "/v1/apps/"+app+"/ingress/agents/roots/front/agent-card.json", "", "", nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"defaultInputModes":["text/plain","image/png"]`, "text, then the task root's declared types")

	ana := n.Identity("ana", "customer")
	cl := newA2AClient(t, n, app, "agents", "front", ana.Token)
	task := cl.sendFiles(withParts("m1", map[string]any{"text": "here is a picture"}, rawPart("pixel.png", "image/png", pixelPNG)))
	require.Equal(t, "TASK_STATE_COMPLETED", task.Status.State)

	// what the actor got: a blob of the session under the person's name, of the sniffed type
	var texts []string
	for _, a := range task.Artifacts {
		for _, p := range a.Parts {
			if s, ok := p["text"].(string); ok {
				texts = append(texts, s)
			}
		}
	}
	assert.Equal(t, []string{"got pixel.png:image/png"}, texts)
	held, err := n.App.Blobs.Artifacts.List(n.Ctx, task.ContextID)
	require.NoError(t, err)
	var stored bool
	for _, a := range held {
		if a.Ref == domain.ArtifactRef(pixelPNG) {
			stored = true
			assert.Equal(t, "image/png", a.Mime)
			assert.Equal(t, "ana", a.CreatedBy, "by the caller, as an upload is")
		}
	}
	assert.True(t, stored, "the raw part is a blob of the context's session")

	// what it made: small inline, big by url
	small := task.artifact("small")
	require.Len(t, small, 1)
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("a,b\n1,2\n")), small[0]["raw"])
	assert.Equal(t, "small.csv", small[0]["filename"])
	assert.Equal(t, "text/csv", small[0]["mediaType"])
	assert.NotContains(t, small[0], "url")

	big := task.artifact("big")
	require.Len(t, big, 1)
	u, _ := big[0]["url"].(string)
	require.True(t, strings.HasPrefix(u, n.URL()+"/v1/apps/"+app+"/sessions/"+task.ContextID+"/artifacts/art_"), u)
	assert.Equal(t, "big.txt", big[0]["filename"])
	assert.Equal(t, "text/plain", big[0]["mediaType"])
	assert.NotContains(t, big[0], "raw")
	req, err := http.NewRequestWithContext(n.Ctx, http.MethodGet, u, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+ana.Token)
	res, err := n.Server().Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, strings.Repeat("x", 300*1024), string(data), "the client's own token downloads it")
	assert.Contains(t, res.Header.Get("Content-Disposition"), "big.txt")
}

// A raw part goes through what an upload goes through: its bytes must be what it says (the sniff),
// inside the root's declared types and size, and acceptable to every scanner the node runs. A
// refusal is an invalid-params error and stores nothing.
func TestA2ARawPartIsRefusedLikeAnUpload(t *testing.T) {
	av := scannertest.Refusing("av", "virus", "the file is a virus")
	n, app := filesNode(t, false, arbortest.WithArborOptions(arbor.WithAttachmentScanner(av)))
	ana := n.Identity("ana", "customer")
	cl := newA2AClient(t, n, app, "agents", "front", ana.Token)

	// a context with one good file in it, to send the refused ones to
	first := cl.sendFiles(withParts("m-first", map[string]any{"text": "look"}, rawPart("ok.txt", "text/plain", []byte("fine"))))
	require.Equal(t, "TASK_STATE_COMPLETED", first.Status.State)
	sid := first.ContextID
	before, err := n.App.Stores.Artifacts.List(n.Ctx, sid)
	require.NoError(t, err)

	bad := map[string][]byte{"lie": []byte("this is not a picture"), "type": []byte("%PDF-1.4\n%%EOF"), "big": []byte(strings.Repeat("x", 4096)), "virus": []byte("virus")}
	refused := func(name string, part map[string]any) {
		t.Helper()
		_, e := cl.call("SendMessage", inContext(withParts("m-"+name, map[string]any{"text": "look"}, part), sid))
		require.NotNil(t, e, name)
		assert.Equal(t, -32602, e.Code, "%s: %+v", name, e)
	}
	refused("lie", rawPart("a.png", "image/png", bad["lie"]))
	refused("type", rawPart("a.pdf", "application/pdf", bad["type"]))
	refused("big", rawPart("big.txt", "text/plain", bad["big"]))
	refused("virus", rawPart("v.txt", "text/plain", bad["virus"]))
	refused("b64", map[string]any{"raw": "***not base64***", "filename": "a.png", "mediaType": "image/png"})
	assert.Equal(t, 2, av.Calls(), "the scanner saw what passed the cheaper checks: the good file and the virus")
	assert.Equal(t, []string{domain.AttachmentFromA2ARaw, domain.AttachmentFromA2ARaw}, av.Sources())

	after, err := n.App.Stores.Artifacts.List(n.Ctx, sid)
	require.NoError(t, err)
	assert.Len(t, after, len(before), "a refused file stores nothing")
	for _, a := range after {
		for name, data := range bad {
			assert.NotEqual(t, domain.ArtifactRef(data), a.Ref, name)
		}
	}

	// and a file that is fine still goes through
	task := cl.sendFiles(inContext(withParts("m-ok", map[string]any{"text": "look"}, rawPart("ok2.txt", "text/plain", []byte("fine too"))), sid))
	assert.Equal(t, "TASK_STATE_COMPLETED", task.Status.State)
}

// A url part is refused unless attachments.fetch_urls is on; nothing is fetched.
func TestA2AURLPartIsRefusedUnlessFetchURLsIsOn(t *testing.T) {
	tr := &fileTransport{handle: func(r *http.Request) (*http.Response, error) {
		return okFile(r, "image/png", strings.NewReader(string(pixelPNG)))
	}}
	n, app := filesNode(t, false, arbortest.WithArborOptions(arbor.WithHTTPTransport(tr), arbor.WithHTTPResolver(nameDNS{})))
	cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
	_, e := cl.call("SendMessage", withParts("m1", map[string]any{"text": "see"}, urlPart("a.png", "image/png", "https://files.example.test/a.png")))
	require.NotNil(t, e)
	assert.Equal(t, -32005, e.Code, "ContentTypeNotSupported: %+v", e)
	assert.Contains(t, e.Message, "fetch_urls")
	assert.Empty(t, tr.urls(), "no request left the node")
}

// With attachments.fetch_urls on, a url part is fetched through the egress guard: https only, a
// name that resolves to a private address refused before a request is made, a redirect to one
// refused at the hop, a body past the root's size stopped mid-stream, no credential sent.
func TestA2AURLPartGoesThroughTheEgressGuard(t *testing.T) {
	endl := &endless{}
	tr := &fileTransport{}
	tr.handle = func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/a.png":
			return okFile(r, "image/png", strings.NewReader(string(pixelPNG)))
		case "/redirect":
			h := http.Header{}
			h.Set("Location", "https://internal.example.test/a.png")
			return &http.Response{StatusCode: 302, Header: h, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		case "/plain":
			h := http.Header{}
			h.Set("Location", "http://files.example.test/a.png")
			return &http.Response{StatusCode: 302, Header: h, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		case "/endless":
			return okFile(r, "text/plain", endl)
		case "/missing":
			return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("no")), Request: r}, nil
		}
		return nil, io.EOF
	}
	n, app := filesNode(t, true, arbortest.WithArborOptions(arbor.WithHTTPTransport(tr), arbor.WithHTTPResolver(nameDNS{})))
	cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
	send := func(id, mime, u string) (fileTask, *rpcErr) {
		t.Helper()
		res, e := cl.call("SendMessage", withParts(id, map[string]any{"text": "see"}, urlPart("f", mime, u)))
		if e != nil {
			return fileTask{}, e
		}
		var out struct {
			Task fileTask `json:"task"`
		}
		require.NoError(t, json.Unmarshal(res, &out))
		return out.Task, nil
	}

	// a public file is fetched, with no credential, adopted under the part's name and type
	task, e := send("ok", "image/png", "https://files.example.test/a.png")
	require.Nil(t, e, "%+v", e)
	assert.Equal(t, "TASK_STATE_COMPLETED", task.Status.State)
	req := tr.request(0)
	assert.Empty(t, req.Header.Get("Authorization"))
	assert.Empty(t, req.Header.Get("Cookie"))
	held, err := n.App.Blobs.Artifacts.List(n.Ctx, task.ContextID)
	require.NoError(t, err)
	var adopted bool
	for _, a := range held {
		adopted = adopted || a.Ref == domain.ArtifactRef(pixelPNG)
	}
	assert.True(t, adopted, "the fetched bytes are a blob of the session: a replay never reads the url")
	fetched := len(tr.urls())

	refused := func(name, mime, u string, want string) {
		t.Helper()
		_, e := send("m-"+name, mime, u)
		require.NotNil(t, e, name)
		assert.Equal(t, -32602, e.Code, "%s: %+v", name, e)
		assert.Contains(t, strings.ToLower(e.Message), want, name)
	}
	before := len(tr.urls())
	refused("private", "image/png", "https://internal.example.test/a.png", "address")
	refused("http", "image/png", "http://files.example.test/a.png", "https")
	assert.Len(t, tr.urls(), before, "a private name and a plain http url never reach the transport")

	refused("redirect", "image/png", "https://files.example.test/redirect", "address")
	assert.Equal(t, []string{"https://files.example.test/redirect"}, tr.urls()[before:], "the redirect was asked for, its target never")
	before = len(tr.urls())
	refused("downgrade", "image/png", "https://files.example.test/plain", "https")
	assert.Len(t, tr.urls(), before+1, "a redirect to plain http is not followed")

	refused("missing", "image/png", "https://files.example.test/missing", "404")

	refused("endless", "text/plain", "https://files.example.test/endless", "larger")
	assert.LessOrEqual(t, endl.total(), 2048+1, "the stream was read up to the root's maxBytes and one byte more, no further")
	assert.Greater(t, endl.total(), 2048, "and it was the size that stopped it")
	_ = fetched
}

// A stream carries the files an artifact is: an artifact update whose parts are the file (raw when
// small, a url to the download route when not), as the task read afterwards has them.
func TestA2AStreamCarriesTheFilesOfAnArtifact(t *testing.T) {
	n, app := filesNode(t, false)
	cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
	events := cl.stream("SendStreamingMessage", withParts("m1", map[string]any{"text": "go"}, rawPart("pixel.png", "image/png", pixelPNG)))
	parts := map[string][]map[string]any{}
	for _, raw := range events {
		var ev struct {
			ArtifactUpdate *struct {
				Artifact struct {
					ArtifactID string           `json:"artifactId"`
					Parts      []map[string]any `json:"parts"`
				} `json:"artifact"`
			} `json:"artifactUpdate"`
		}
		require.NoError(t, json.Unmarshal(raw, &ev))
		if ev.ArtifactUpdate != nil {
			parts[ev.ArtifactUpdate.Artifact.ArtifactID] = ev.ArtifactUpdate.Artifact.Parts
		}
	}
	require.Contains(t, parts, "small")
	require.Len(t, parts["small"], 1)
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("a,b\n1,2\n")), parts["small"][0]["raw"])
	assert.Equal(t, "small.csv", parts["small"][0]["filename"])
	require.Contains(t, parts, "big")
	require.Len(t, parts["big"], 1)
	u, _ := parts["big"][0]["url"].(string)
	assert.True(t, strings.HasPrefix(u, n.URL()+"/v1/apps/"+app+"/sessions/"), u)
}
