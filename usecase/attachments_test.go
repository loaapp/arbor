package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// attachmentsManifest has one root per declaration the door reads: none
// declares nothing (so it refuses every attachment), pics takes images up to
// 40 bytes, two at a time, docs takes PDF and text, svg declares a type the
// node's ceiling list leaves out, and many takes any text up to the
// platform's 32.
const attachmentsManifest = `{
  "app": "desk",
  "session": {"roles": {
    "customer": {"max": 1, "principal": true, "may": ["session.upload"]}
  }, "exposed": ["none", "pics", "docs", "svg", "many"]},
  "roots": ["none", "pics", "docs", "svg", "many"],
  "agents": {
    "none": {"modules": {}, "participants": ["customer"]},
    "pics": {"modules": {}, "participants": ["customer"], "accepts": {"types": ["image/*"], "max_bytes": 40, "max_count": 2}},
    "docs": {"modules": {}, "participants": ["customer"], "accepts": {"types": ["application/pdf", "text/plain"]}},
    "svg":  {"modules": {}, "participants": ["customer"], "accepts": {"types": ["image/svg+xml"]}},
    "many": {"modules": {}, "participants": ["customer"], "accepts": {"types": ["text/plain"]}}
  }
}`

type attachmentsEnv struct {
	*env
	arts     *memory.ArtifactStore
	blobs    usecase.Blobs
	attach   *domain.AttachmentSettings
	sid      string
	roots    map[string]string
	previous func(context.Context, string) (domain.AppSettings, error)
}

func newAttachmentsEnv(t *testing.T) *attachmentsEnv {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, attachmentsManifest)
	_, err := e.putSettings.Do(as(service), envDoc(domain.AppSettings{App: "desk", Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience(domain.AudienceCustomer)}}}))
	require.NoError(t, err)
	e.revise(t, "desk")
	a := &attachmentsEnv{env: e, arts: memory.NewArtifactStore()}
	settings := func(context.Context, string) (domain.AppSettings, error) {
		return domain.AppSettings{App: "desk", Attachments: a.attach}, nil
	}
	a.blobs = usecase.Blobs{Artifacts: a.arts, Clock: e.clock, Settings: settings}
	a.post = usecase.PostMessage{Coord: e.coord, Artifacts: a.arts, Clock: e.clock, IDs: e.ids, Settings: settings}
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "desk"})
	require.NoError(t, err)
	a.sid, a.roots = res.Session.ID, res.Roots
	for _, id := range a.roots {
		e.bootAgent(t, id)
	}
	return a
}

// upload is a customer's upload through the use case, as the edge calls it.
func (a *attachmentsEnv) upload(t *testing.T, mime string, data []byte) (domain.Artifact, error) {
	t.Helper()
	return call(as(customer), a.coord, a.sid, "", func(ctx context.Context, c domain.Caller, _ struct{}) (domain.Artifact, error) {
		return a.blobs.Put(ctx, c, mime, data)
	}, struct{}{})
}

func (a *attachmentsEnv) mustUpload(t *testing.T, mime string, data []byte) domain.Artifact {
	t.Helper()
	art, err := a.upload(t, mime, data)
	require.NoError(t, err)
	return art
}

func (a *attachmentsEnv) sendAs(t *testing.T, id domain.Identity, root string, attachments ...map[string]string) error {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"text": "look", "attachments": attachments})
	require.NoError(t, err)
	_, err = call(as(id), a.coord, a.sid, "", a.post.Do, usecase.PostMessageCmd{AgentID: a.roots[root], Payload: payload})
	return err
}

func (a *attachmentsEnv) send(t *testing.T, root string, attachments ...map[string]string) error {
	t.Helper()
	return a.sendAs(t, customer, root, attachments...)
}

func ref(r domain.Artifact, name string) map[string]string {
	return map[string]string{"ref": r.Ref, "name": name}
}

var (
	tinyPNG  = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 8)...) // 16 bytes
	bigPNG   = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	tinyPDF  = []byte("%PDF-1.7\n%%EOF\n")
	tinySVG  = []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)
	tinyText = []byte("hello\n")
)

func refusalDetail(t *testing.T, err error, code string) domain.Detail {
	t.Helper()
	require.Error(t, err)
	for _, d := range domain.As(err).Details {
		if d.Code == code {
			return d
		}
	}
	t.Fatalf("no detail %q in %v", code, domain.As(err).Details)
	return domain.Detail{}
}

// The door's table of refusals (docs/2026-12-26-design-attachments.md §3, §4): every
// attachment is checked against what the actor declares, the node's ceiling
// list and what the caller may read, and a refused post lands nothing.
func TestPostMessage_AttachmentRefusals(t *testing.T) {
	a := newAttachmentsEnv(t)
	png := a.mustUpload(t, "image/png", tinyPNG)
	pdf := a.mustUpload(t, "application/pdf", tinyPDF)
	big := a.mustUpload(t, "image/png", bigPNG)
	txt := a.mustUpload(t, "text/plain", tinyText)
	// a blob stored before the node's ceiling list left its type out
	svg, err := a.arts.Put(context.Background(), a.sid, "image/svg+xml", tinySVG, customer.Subject, T0)
	require.NoError(t, err)
	// another client's blob: a subject no participant of the session holds
	theirs, err := a.arts.Put(context.Background(), a.sid, "image/png", append(tinyPNG, 1), "stranger", T0)
	require.NoError(t, err)

	cases := []struct {
		name   string
		root   string
		refs   []map[string]string
		code   string
		detail string
	}{
		{"an actor that declares none takes none", "none", []map[string]string{ref(png, "a.png")}, domain.CodeAttachments, domain.DetailNotAccepted},
		{"a type the actor does not accept", "pics", []map[string]string{ref(pdf, "a.pdf")}, domain.CodeAttachments, domain.DetailType},
		{"a type the node's ceiling list leaves out", "svg", []map[string]string{ref(svg, "a.svg")}, domain.CodeAttachments, domain.DetailCeiling},
		{"one attachment over the actor's size", "pics", []map[string]string{ref(big, "big.png")}, domain.CodeAttachments, domain.DetailMaxBytes},
		{"more attachments than the actor takes", "pics", []map[string]string{ref(png, "1.png"), ref(png, "2.png"), ref(png, "3.png")}, domain.CodeAttachments, domain.DetailMaxCount},
		{"a ref that is not the caller's to read", "pics", []map[string]string{ref(theirs, "x.png")}, "not_found.artifact", ""},
		{"a ref nothing holds", "pics", []map[string]string{{"ref": "art_nope", "name": "x.png"}}, "not_found.artifact", ""},
		{"an attachment without a name", "pics", []map[string]string{{"ref": png.Ref}}, "req.invalid", ""},
	}
	for _, c := range cases {
		err := a.send(t, c.root, c.refs...)
		require.Error(t, err, c.name)
		assert.True(t, domain.HasCode(err, c.code), "%s: %v", c.name, err)
		if c.detail != "" {
			d := refusalDetail(t, err, c.detail)
			assert.Equal(t, "payload.attachments", d.Field, c.name)
		}
		assert.Empty(t, a.dueFor(t, a.roots[c.root]), "%s: a refused post lands nothing", c.name)
	}

	// the refusal says what the actor accepts, in words an implementor can act on
	err = a.send(t, "pics", ref(pdf, "a.pdf"))
	assert.Contains(t, domain.As(err).Reason, "image/*")
	err = a.send(t, "none", ref(png, "a.png"))
	assert.Contains(t, domain.As(err).Reason, ".accepts(")

	// what fits lands, and the payload keeps the cleaned, typed list
	require.NoError(t, a.send(t, "pics", map[string]string{"ref": png.Ref, "name": "../../holiday/beach.png", "mime": "image/png"}))
	require.NoError(t, a.send(t, "docs", ref(pdf, "brief.pdf"), ref(txt, "notes.txt")))
	due := a.dueFor(t, a.roots["pics"])
	require.Len(t, due, 1)
	var got struct {
		Text        string              `json:"text"`
		Attachments []domain.Attachment `json:"attachments"`
		Artifacts   json.RawMessage     `json:"artifacts"`
	}
	require.NoError(t, json.Unmarshal(due[0].Payload, &got))
	assert.Equal(t, []domain.Attachment{{Ref: png.Ref, Name: "beach.png", Mime: "image/png"}}, got.Attachments)
	assert.Nil(t, got.Artifacts)

	// a message with no attachment reaches an actor that declares none
	plain, _ := json.Marshal(map[string]any{"text": "hi"})
	_, err = call(as(customer), a.coord, a.sid, "", a.post.Do, usecase.PostMessageCmd{AgentID: a.roots["none"], Payload: plain})
	require.NoError(t, err)
	empty, _ := json.Marshal(map[string]any{"text": "hi", "attachments": []any{}})
	_, err = call(as(customer), a.coord, a.sid, "", a.post.Do, usecase.PostMessageCmd{AgentID: a.roots["none"], Payload: empty})
	require.NoError(t, err)
}

// An actor that declares no count takes up to the platform's 32.
func TestPostMessage_AttachmentCountCeilingIs32(t *testing.T) {
	a := newAttachmentsEnv(t)
	var refs []map[string]string
	for i := 0; i < domain.MaxMessageAttachments+1; i++ {
		art := a.mustUpload(t, "text/plain", []byte(strings.Repeat("x", i+1)))
		refs = append(refs, ref(art, "n.txt"))
	}
	err := a.send(t, "many", refs...)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeAttachments), err)
	refusalDetail(t, err, domain.DetailMaxCount)
	require.NoError(t, a.send(t, "many", refs[:domain.MaxMessageAttachments]...))
}

// The node's ceiling list holds over every actor: a root declares within it,
// and the list is the environment's to widen.
func TestPostMessage_TheCeilingListIsTheEnvironments(t *testing.T) {
	a := newAttachmentsEnv(t)
	svg, err := a.arts.Put(context.Background(), a.sid, "image/svg+xml", tinySVG, customer.Subject, T0)
	require.NoError(t, err)
	err = a.send(t, "svg", ref(svg, "a.svg"))
	refusalDetail(t, err, domain.DetailCeiling)

	a.attach = &domain.AttachmentSettings{Types: append(domain.DefaultAttachmentTypes(), "image/svg+xml")}
	require.NoError(t, a.send(t, "svg", ref(svg, "a.svg")), "widened by the operator")
}

// The upload: the declared type must be in the ceiling list and must not
// contradict the bytes; a refused upload stores nothing.
func TestBlobs_UploadSniffAndCeiling(t *testing.T) {
	a := newAttachmentsEnv(t)
	for name, c := range map[string]struct {
		mime string
		data []byte
		code string
	}{
		"a png declared as jpeg":   {"image/jpeg", tinyPNG, domain.CodeAttachmentType},
		"text declared as a png":   {"image/png", tinyText, domain.CodeAttachmentType},
		"a pdf declared as text":   {"text/plain", tinyPDF, domain.CodeAttachmentType},
		"svg is off the ceiling":   {"image/svg+xml", tinySVG, domain.CodeAttachmentType},
		"html is off the ceiling":  {"text/html", []byte("<html></html>"), domain.CodeAttachmentType},
		"a zip is off the ceiling": {"application/zip", []byte("PK\x03\x04"), domain.CodeAttachmentType},
	} {
		_, err := a.upload(t, c.mime, c.data)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, c.code), "%s: %v", name, err)
	}
	list, err := a.arts.List(context.Background(), a.sid)
	require.NoError(t, err)
	assert.Empty(t, list, "a refused upload stores nothing")

	art := a.mustUpload(t, "text/csv", []byte("a,b\n1,2\n"))
	assert.Equal(t, "text/csv", art.Mime)

	a.attach = &domain.AttachmentSettings{Types: []string{"application/zip"}}
	a.mustUpload(t, "application/zip", []byte("PK\x03\x04"))
	_, err = a.upload(t, "image/png", tinyPNG)
	assert.True(t, domain.HasCode(err, domain.CodeAttachmentType), "a narrowed list takes the png out: %v", err)
}

// attachments.session_bytes: a session's uploads total at most the cap; the
// one that would pass it is limit.attachments and stores nothing.
func TestBlobs_SessionBytes(t *testing.T) {
	a := newAttachmentsEnv(t)
	a.attach = &domain.AttachmentSettings{SessionBytes: 30}
	a.mustUpload(t, "text/plain", []byte(strings.Repeat("a", 20)))
	_, err := a.upload(t, "text/plain", []byte(strings.Repeat("b", 11)))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeLimitAttachments), err)
	list, err := a.arts.List(context.Background(), a.sid)
	require.NoError(t, err)
	assert.Len(t, list, 1)
	// the same bytes again are the same blob: no growth
	a.mustUpload(t, "text/plain", []byte(strings.Repeat("a", 20)))
	a.mustUpload(t, "text/plain", []byte(strings.Repeat("c", 10)))
}
