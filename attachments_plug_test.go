package arbor_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/convertertest"
	"github.com/loaapp/arbor/domain/scannertest"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// The attachment plug points on a booted node (docs/2026-12-26-design-
// attachments.md §15): arbor.WithAttachmentScanner sees every upload,
// arbor.WithAttachmentConverter turns a file the model cannot read into text
// when its message is consumed, and the node's reflection names what runs.

const vndApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You read what people send.' })
  .accepts({ types: ['application/vnd.test', 'text/plain'] })
  .wake('chat');

export default bundle({ app: 'plugdesk', roots: [desk], session: { exposed: [desk] } });
`

// plug is a booted node with one agent that accepts a made-up type and
// plain text, a session open on it, and what a test does with it.
type plug struct {
	n      *arbortest.Node
	sid    string
	root   string
	upload func(mime string, data []byte) (domain.Artifact, error)
	post   func(art domain.Artifact, name string)
}

func bootPlug(t *testing.T, opts ...arbor.Option) *plug {
	t.Helper()
	n := arbortest.New(t, arbortest.WithArborOptions(opts...))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(vndApp)}})
	n.PutSettings(domain.AppSettings{App: app,
		Roles:       map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}},
		Attachments: &domain.AttachmentSettings{Types: append(domain.DefaultAttachmentTypes(), "application/vnd.test")}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	ctx := ops.Context(n.Ctx)
	c, err := n.App.Callers.Session(ctx, sid)
	require.NoError(t, err)
	root, err := n.App.Roots.OpenRoot(ctx, c, "desk", domain.ActionPost)
	require.NoError(t, err)
	return &plug{n: n, sid: sid, root: root.Agent.ID,
		upload: func(mime string, data []byte) (domain.Artifact, error) { return n.App.Blobs.Put(ctx, c, mime, data) },
		post: func(art domain.Artifact, name string) {
			payload, _ := json.Marshal(map[string]any{"text": "read this", "attachments": []map[string]string{{"ref": art.Ref, "name": name}}})
			_, err := n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: root.Agent.ID, Payload: payload})
			require.NoError(t, err)
			n.Kick()
		}}
}

// answered waits until the agent has replied n times.
func (p *plug) answered(n int) {
	p.n.WaitLedger(p.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, p.root)) >= n })
}

// A scanner the embedder plugs in sees the upload; what it refuses is stored
// nowhere, what it replaces is what the session holds.
func TestWithAttachmentScannerSeesEveryUpload(t *testing.T) {
	dlp := scannertest.NewMemory("dlp", func(_ domain.AttachmentCandidate, data []byte) domain.AttachmentVerdict {
		switch string(data) {
		case "virus":
			return domain.AttachmentVerdict{Action: domain.AttachmentRefuse, Reason: "the file is a virus"}
		case "ssn 078-05-1120":
			return domain.AttachmentVerdict{Action: domain.AttachmentReplace, Replacement: []byte("ssn ***")}
		}
		return domain.AttachmentVerdict{Action: domain.AttachmentAllow}
	})
	p := bootPlug(t, arbor.WithAttachmentScanner(dlp))

	_, err := p.upload("text/plain", []byte("virus"))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeAttachmentRefused), "%v", err)
	held, err := p.n.App.Blobs.Artifacts.List(p.n.Ctx, p.sid)
	require.NoError(t, err)
	assert.Empty(t, held, "a refused upload stores nothing")

	art, err := p.upload("text/plain", []byte("ssn 078-05-1120"))
	require.NoError(t, err)
	assert.Equal(t, domain.ArtifactRef([]byte("ssn ***")), art.Ref)
	assert.Equal(t, 2, dlp.Calls(), "once per upload")

	refl := p.n.App.Node.Reflection().Attachments
	require.NotNil(t, refl)
	assert.Equal(t, []string{"dlp"}, refl.Scanners, "a replaced piece is named in the node's reflection")
}

// A converter the embedder plugs in turns a file the model cannot read into
// the text the model reads, once; the node's reflection names it.
func TestWithAttachmentConverterTurnsAFileIntoText(t *testing.T) {
	conv := convertertest.NewMemory("vnd2text", func(s string) string { return "TEXT OF " + s })
	p := bootPlug(t, arbor.WithAttachmentConverter(domain.MatchMimes("application/vnd.test"), conv))
	art, err := p.upload("application/vnd.test", []byte("sheet body"))
	require.NoError(t, err)
	p.post(art, "sheet.vnd")
	p.answered(1)

	assert.Equal(t, 1, conv.Count())
	var seen bool
	for _, req := range p.n.Model.Requests() {
		seen = seen || arbortest.AnyUserTextContains(req, "TEXT OF sheet body")
	}
	assert.True(t, seen, "the model read the converted text")
	refl := p.n.App.Node.Reflection().Attachments
	require.NotNil(t, refl)
	assert.Equal(t, []string{"vnd2text", "builtin:text"}, refl.Converters, "the embedder's first, the shipped text inliner after")
}

// A node given neither option runs no scanner and the text inliner alone, and
// says so.
func TestTheDefaultPlugPointsAreNamed(t *testing.T) {
	p := bootPlug(t)
	refl := p.n.App.Node.Reflection().Attachments
	require.NotNil(t, refl)
	assert.Empty(t, refl.Scanners)
	assert.Equal(t, []string{"builtin:text"}, refl.Converters)
	// and a file of a type nothing converts is the note it always was
	art, err := p.upload("application/vnd.test", []byte("sheet body"))
	require.NoError(t, err)
	p.post(art, "sheet.vnd")
	p.answered(1)
	var seen bool
	for _, req := range p.n.Model.Requests() {
		seen = seen || arbortest.AnyUserTextContains(req, "cannot read")
	}
	assert.True(t, seen, "the model is told it cannot read it")
}

// Telemetry carries facts about attachments and never content (§11): no
// filename, no text a scanner or a converter saw or made, in a span, a log
// record, a log line or an error's words, whether the scan, the conversion or
// either's failure.
func TestTheSeamsPutNoContentInTelemetry(t *testing.T) {
	const name, content = "Q3-layoffs.vnd", "PLANTED-CONTENT-77"
	var logs syncBuffer
	dlp := scannertest.NewMemory("dlp", func(_ domain.AttachmentCandidate, data []byte) domain.AttachmentVerdict {
		if string(data) == "refuse "+content {
			return domain.AttachmentVerdict{Action: domain.AttachmentRefuse, Reason: "not allowed"}
		}
		return domain.AttachmentVerdict{Action: domain.AttachmentAllow}
	})
	conv := convertertest.NewMemory("vnd2text", nil)
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.LogWriter = &logs }),
		arbortest.WithArborOptions(arbor.WithAttachmentScanner(dlp), arbor.WithAttachmentConverter(domain.MatchMimes("application/vnd.test"), conv)))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(vndApp)}})
	n.PutSettings(domain.AppSettings{App: app,
		Roles:       map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}},
		Attachments: &domain.AttachmentSettings{Types: append(domain.DefaultAttachmentTypes(), "application/vnd.test")}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	ctx := ops.Context(n.Ctx)
	c, err := n.App.Callers.Session(ctx, sid)
	require.NoError(t, err)
	root, err := n.App.Roots.OpenRoot(ctx, c, "desk", domain.ActionPost)
	require.NoError(t, err)
	post := func(art domain.Artifact) {
		payload, _ := json.Marshal(map[string]any{"text": "read this", "attachments": []map[string]string{{"ref": art.Ref, "name": name}}})
		_, err := n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: root.Agent.ID, Payload: payload})
		require.NoError(t, err)
		n.Kick()
	}
	answered := func(k int) {
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root.Agent.ID)) >= k })
	}

	_, err = n.App.Blobs.Put(ctx, c, "text/plain", []byte("refuse "+content))
	require.Error(t, err)
	words := err.Error() + fmt.Sprint(domain.As(err).Details)
	ok, err := n.App.Blobs.Put(ctx, c, "application/vnd.test", []byte("ok "+content))
	require.NoError(t, err)
	post(ok) // converted
	answered(1)
	conv.SetDown(true)
	failing, err := n.App.Blobs.Put(ctx, c, "application/vnd.test", []byte("down "+content))
	require.NoError(t, err)
	post(failing) // not converted
	answered(2)
	require.Equal(t, 2, conv.Count())

	for _, planted := range []string{name, content} {
		assert.NotContains(t, words, planted)
		spans := n.App.Telemetry.Store().Spans(telemetry.Query{})
		require.NotEmpty(t, spans)
		for _, sp := range spans {
			assert.NotContains(t, fmt.Sprintf("%+v", sp), planted)
		}
		for _, l := range n.App.Telemetry.Store().Logs(telemetry.Query{}) {
			assert.NotContains(t, fmt.Sprintf("%+v", l), planted)
		}
		assert.NotContains(t, logs.String(), planted)
	}
}
