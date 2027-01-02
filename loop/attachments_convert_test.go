package loop_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/artifact"
	"github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/domain/convertertest"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// The converter (docs/2026-12-26-design-attachments.md §15.3, and the note
// there that the conversion runs in consume): an attachment of a type the
// model cannot read is asked of the converter once, when its message is
// consumed; the text is put as a derived blob and the user item holds the
// derived ref, so the journal, not the converter, is what a replay and a
// fork read.

const vnd = "application/vnd.test"

func vndChain(c domain.AttachmentConverter) func(*loop.Config) {
	return func(cfg *loop.Config) {
		cfg.AttachmentConverters = domain.AttachmentConverters{{Match: domain.MatchMimes(vnd), Converter: c}}
	}
}

// handles are the artifact handles of a user item: the parts that name a blob.
func handles(t *testing.T, it domain.Item) []domain.ImageRef {
	t.Helper()
	var out []domain.ImageRef
	for _, p := range it.Content.Parts {
		raw := p.Image
		if p.Type == domain.PartInputFile {
			raw = p.File
		}
		var ref domain.ImageRef
		if len(raw) > 0 && raw[0] == '{' && json.Unmarshal(raw, &ref) == nil && ref.Artifact != "" {
			out = append(out, ref)
		}
	}
	return out
}

func firstUser(h *harness) domain.Item {
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser {
			return it
		}
	}
	h.t.Fatal("no user item journaled")
	return domain.Item{}
}

func TestAConvertersTextIsAStoredDerivedBlobAndRunsOnce(t *testing.T) {
	arts := memory.NewArtifactStore()
	conv := convertertest.NewMemory("memory", nil)
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts }, vndChain(conv))
	ctx := context.Background()
	src, err := arts.Put(ctx, h.ses.ID, vnd, []byte("alpha beta"), "u1", t0)
	require.NoError(t, err)

	// turn one: two model calls (a tool round between them)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, {text: "read it"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, attached("what is this?", [2]string{src.Ref, "data.vnd"}))})))
	require.Equal(t, 1, conv.Count(), "one conversion for one (ref, want), though the turn made two model calls")
	assert.Equal(t, []convertertest.Call{{Ref: src.Ref, Want: domain.AttachmentConvertWant{Kind: domain.ConvertToText, MaxBytes: domain.DefaultAttachmentConvertBytes}}}, conv.Calls())

	// the user item in the journal holds the derived ref, and the derived blob holds the text
	hs := handles(t, firstUser(h))
	require.Len(t, hs, 1)
	derived := hs[0]
	assert.NotEqual(t, src.Ref, derived.Artifact)
	assert.Equal(t, "text/plain", derived.MIME)
	art, data, err := arts.Get(ctx, h.ses.ID, derived.Artifact)
	require.NoError(t, err)
	assert.Equal(t, "converted: alpha beta", string(data))
	assert.Equal(t, domain.ArtifactRef(data), derived.Artifact)
	assert.Equal(t, h.agent.ID, art.CreatedBy, "created by the platform's agent, not the uploader")
	assert.Contains(t, art.Description, src.Ref, "the record names its source")

	// the model read the text on both calls, and the index line names the conversion
	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	for i, req := range reqs {
		parts := partsOf(req.Items[0])
		require.Len(t, parts, 2, "call %d", i)
		assert.Contains(t, parts[0].Text, "[attachment data.vnd: "+vnd+", 10 bytes, ref "+src.Ref+", as text: ref "+derived.Artifact+", turn 3]")
		assert.Equal(t, "[attachment data.vnd, text/plain, 21 bytes]\nconverted: alpha beta", parts[1].Text)
	}

	// the step records the conversion, for audit
	var notes []domain.LedgerEventInput
	for _, c := range h.checkpoints {
		notes = append(notes, noted(c.notes, "attachments.converted")...)
	}
	require.Len(t, notes, 1)
	var n map[string]any
	require.NoError(t, json.Unmarshal(notes[0].Payload, &n))
	assert.Equal(t, map[string]any{"source": src.Ref, "want": "text", "derived": derived.Artifact, "converter": "memory"}, n)

	// turn two: the index line only; the converter is not asked again
	h.commitCheckpoints()
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"and?"}`)})))
	assert.Equal(t, 1, conv.Count())
	old := h.gw.requests()[2].Items[0]
	assert.Len(t, partsOf(old), 1)
	assert.Contains(t, old.Text(), "as text: ref "+derived.Artifact)
}

// A replay of the turn (a crash after its first step) and a fork (another
// engine over the same journal) read the journaled item and never convert
// again; a nondeterministic converter cannot change history.
func TestAReplayAndAForkNeverRunTheConverterAgain(t *testing.T) {
	arts := memory.NewArtifactStore()
	conv := convertertest.NewMemory("memory", nil)
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts }, vndChain(conv))
	src, err := arts.Put(context.Background(), h.ses.ID, vnd, []byte("alpha beta"), "u1", t0)
	require.NoError(t, err)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, {text: "done"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, attached("look", [2]string{src.Ref, "data.vnd"}))})))
	require.Equal(t, 1, conv.Count())
	items := h.journaled()
	journal := string(mustJSONOf(items))
	// the turn as a crash left it: everything but its final answer
	crashed := string(mustJSONOf(items[:len(items)-1]))

	// the converter's output changes from now on: a replay that converted again would send it
	conv.Transform = func(string) string { return "a different answer" }

	// replay: a node that resumes the unfinished turn from the journal
	h2 := newHarness(t, func(c *loop.Config) { c.Artifacts = arts }, vndChain(conv))
	tc := h2.crashed(crashed)
	h2.gw.plan = []reply{{text: "resumed"}}
	h2.run(h2.request(tc))
	assert.Equal(t, 1, conv.Count(), "a replay never converts")
	sent := string(mustJSONOf(h2.gw.requests()[0].Items))
	assert.Contains(t, sent, "converted: alpha beta", "it reads the journaled derived ref: the original conversion")
	assert.NotContains(t, sent, "a different answer")

	// fork: a new session's engine over the same journal, the next turn on it
	h3 := newHarness(t, func(c *loop.Config) { c.Artifacts = arts }, vndChain(conv))
	h3.commit(journal, true)
	h3.gw.plan = []reply{{text: "forked"}}
	h3.run(h3.request(h3.turn([]domain.Message{h3.msg(2, domain.KindUserMsg, `{"text":"go on"}`)})))
	assert.Equal(t, 1, conv.Count(), "a fork never converts")
	assert.Contains(t, string(mustJSONOf(h3.gw.requests()[0].Items)), "as text: ref art_")
}

// A converter that fails, a file it cannot read, a store that fails: the
// attachment is the note and the turn goes on.
func TestAFailingConverterDegradesToTheNoteAndNeverParksTheTurn(t *testing.T) {
	cases := map[string]func(*memory.ArtifactStore, *convertertest.Memory){
		"the converter is down": func(_ *memory.ArtifactStore, c *convertertest.Memory) { c.SetDown(true) },
		"the ranged read fails": func(a *memory.ArtifactStore, _ *convertertest.Memory) { a.FailNext("GetRange", nil) },
		"the derived put fails": func(a *memory.ArtifactStore, _ *convertertest.Memory) { a.FailNext("Put", nil) },
		"the converter answers nothing": func(_ *memory.ArtifactStore, c *convertertest.Memory) {
			c.Transform = func(string) string { return "  " }
		},
	}
	for name, arm := range cases {
		t.Run(name, func(t *testing.T) {
			arts := memory.NewArtifactStore()
			conv := convertertest.NewMemory("memory", nil)
			h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts }, vndChain(conv))
			src, err := arts.Put(context.Background(), h.ses.ID, vnd, []byte("alpha beta"), "u1", t0)
			require.NoError(t, err)
			arm(arts, conv)
			h.gw.plan = []reply{{text: "I could not open it"}}
			res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, attached("look", [2]string{src.Ref, "data.vnd"}))})))
			assert.Equal(t, "I could not open it", res.Reply, "the turn is not parked")
			assert.Equal(t, 1, conv.Count(), "asked once, and not again")
			parts := partsOf(h.gw.requests()[0].Items[0])
			require.Len(t, parts, 2)
			assert.Contains(t, parts[0].Text, "could not be converted to text")
			assert.Contains(t, parts[1].Text, "cannot read this type", "the note")
			assert.NotContains(t, string(mustJSONOf(h.gw.requests()[0].Items)), "alpha", "the bytes are never sent")
			list, err := arts.List(context.Background(), h.ses.ID)
			require.NoError(t, err)
			for _, a := range list {
				assert.NotContains(t, a.Description, "converted from", "no derived blob was kept: %s", a.Ref)
			}
			for _, c := range h.checkpoints {
				assert.Empty(t, noted(c.notes, "attachments.converted"), "no conversion happened")
			}
		})
	}
}

// A result over attachments.convert_bytes is refused, by the node, whatever
// the converter says; nothing of it is stored.
func TestAConversionOverTheBoundIsRefused(t *testing.T) {
	arts := memory.NewArtifactStore()
	conv := convertertest.NewMemory("greedy", func(string) string { return strings.Repeat("z", 50) })
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts }, vndChain(conv))
	h.ses.Params = json.RawMessage(`{"attachments":{"convert_bytes":40}}`)
	src, err := arts.Put(context.Background(), h.ses.ID, vnd, []byte("alpha"), "u1", t0)
	require.NoError(t, err)
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, attached("look", [2]string{src.Ref, "data.vnd"}))})))
	require.Equal(t, 1, conv.Count())
	assert.Equal(t, int64(40), conv.Calls()[0].Want.MaxBytes, "the bound is what the session pinned")
	sent := string(mustJSONOf(h.gw.requests()[0].Items))
	assert.Contains(t, sent, "could not be converted to text")
	assert.NotContains(t, sent, "zzzz")
	list, _ := arts.List(context.Background(), h.ses.ID)
	assert.Len(t, list, 1, "only the original is stored")

	// within the bound, the same converter's answer is taken
	arts2 := memory.NewArtifactStore()
	h2 := newHarness(t, func(c *loop.Config) { c.Artifacts = arts2 }, vndChain(convertertest.NewMemory("ok", func(string) string { return strings.Repeat("z", 40) })))
	h2.ses.Params = json.RawMessage(`{"attachments":{"convert_bytes":40}}`)
	src2, _ := arts2.Put(context.Background(), h2.ses.ID, vnd, []byte("alpha"), "u1", t0)
	h2.gw.plan = []reply{{text: "ok"}}
	h2.run(h2.request(h2.turn([]domain.Message{h2.msg(1, domain.KindUserMsg, attached("look", [2]string{src2.Ref, "data.vnd"}))})))
	assert.Contains(t, string(mustJSONOf(h2.gw.requests()[0].Items)), strings.Repeat("z", 40))
}

// firing is a timer source that fires the wait of one length and holds every
// other (a model call's own watch among them): at once, or, when after is
// set, once that channel is closed (the converter has started), so the
// deadline never beats the call it is meant to cut short.
type firing struct {
	d     time.Duration
	after <-chan struct{}
}

func (f firing) After(d time.Duration) <-chan time.Time {
	if d != f.d {
		return nil
	}
	ch := make(chan time.Time, 1)
	if f.after == nil {
		ch <- t0
		return ch
	}
	go func() {
		<-f.after
		ch <- t0
	}()
	return ch
}

// A converter past attachments.convert_timeout is given up on: its context
// is cancelled, the attachment is the note, and the turn goes on.
func TestAConverterPastItsDeadlineIsGivenUp(t *testing.T) {
	arts := memory.NewArtifactStore()
	hung := &hungConverter{started: make(chan struct{})}
	h := newHarness(t, func(c *loop.Config) {
		c.Artifacts = arts
		c.CallTimers = firing{d: 7 * time.Second, after: hung.started}
	}, vndChain(hung))
	h.ses.Params = json.RawMessage(`{"attachments":{"convert_timeout":"7s"}}`)
	src, err := arts.Put(context.Background(), h.ses.ID, vnd, []byte("alpha"), "u1", t0)
	require.NoError(t, err)
	h.gw.plan = []reply{{text: "moving on"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, attached("look", [2]string{src.Ref, "data.vnd"}))})))
	assert.Equal(t, "moving on", res.Reply)
	assert.Equal(t, 1, hung.calls)
	assert.True(t, hung.cancelled, "the converter's context was cancelled at the deadline")
	assert.Contains(t, string(mustJSONOf(h.gw.requests()[0].Items)), "could not be converted to text")
}

type hungConverter struct {
	calls     int
	cancelled bool
	started   chan struct{} // closed when Convert is entered
}

func (*hungConverter) Name() string { return "hung" }
func (c *hungConverter) Convert(ctx context.Context, _ domain.AttachmentConvertSource, _ domain.AttachmentConvertWant) ([]domain.Part, error) {
	c.calls++
	if c.started != nil {
		close(c.started)
	}
	<-ctx.Done()
	c.cancelled = true
	return nil, domain.Unavailable("cut short", ctx.Err())
}

// What the loop reads itself is never asked of a converter, and a type no
// converter takes stays the note it always was.
func TestOnlyWhatTheModelCannotReadIsConverted(t *testing.T) {
	arts := memory.NewArtifactStore()
	conv := convertertest.NewMemory("all", nil)
	h := newHarness(t, func(c *loop.Config) {
		c.Artifacts = arts
		c.AttachmentConverters = domain.AttachmentConverters{{Match: domain.MatchMimes("*/*", "image/*", "application/*", "text/*"), Converter: conv}}
	})
	ctx := context.Background()
	png, _ := arts.Put(ctx, h.ses.ID, "image/png", fakePNG(64), "u1", t0)
	pdf, _ := arts.Put(ctx, h.ses.ID, "application/pdf", []byte("%PDF-1.7 x"), "u1", t0)
	csv, _ := arts.Put(ctx, h.ses.ID, "text/csv", []byte("a,b\n"), "u1", t0)
	zip, _ := arts.Put(ctx, h.ses.ID, "application/zip", []byte("PK\x03\x04zip"), "u1", t0)
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, attached("all",
		[2]string{png.Ref, "p.png"}, [2]string{pdf.Ref, "r.pdf"}, [2]string{csv.Ref, "s.csv"}, [2]string{zip.Ref, "b.zip"}))})))
	calls := conv.Calls()
	require.Len(t, calls, 1, "the png, the pdf and the csv are the loop's own")
	assert.Equal(t, zip.Ref, calls[0].Ref)

	// no converter for the type: the note, no call
	h2 := newHarness(t, func(c *loop.Config) { c.Artifacts = arts }, vndChain(conv))
	other, _ := arts.Put(ctx, h2.ses.ID, "application/x-other", []byte("bytes"), "u1", t0)
	h2.gw.plan = []reply{{text: "ok"}}
	h2.run(h2.request(h2.turn([]domain.Message{h2.msg(1, domain.KindUserMsg, attached("x", [2]string{other.Ref, "o.bin"}))})))
	assert.Len(t, conv.Calls(), 1, "no converter takes this type, none was asked")
	assert.Contains(t, string(mustJSONOf(h2.gw.requests()[0].Items)), "cannot read this type")
}

// The node's shipped chain converts a text format the loop does not read
// itself (an operator widened the ceiling list), through the text inliner.
func TestTheShippedTextInlinerConvertsATextFormat(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) {
		c.Artifacts = arts
		c.AttachmentConverters = domain.DefaultAttachmentConverters()
	})
	src, _ := arts.Put(context.Background(), h.ses.ID, "application/x-ndjson", []byte("{\"a\":1}\n{\"a\":2}\n"), "u1", t0)
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, attached("rows", [2]string{src.Ref, "rows.ndjson"}))})))
	parts := partsOf(h.gw.requests()[0].Items[0])
	require.Len(t, parts, 2)
	assert.Equal(t, "[attachment rows.ndjson, text/plain, 16 bytes]\n{\"a\":1}\n{\"a\":2}\n", parts[1].Text)
}

// Sealing: the derived text is sealed under the partition's key even where
// the original is under the uploader's, so it outlives the original's
// removal (docs/2026-12-26-design-attachments.md §10); a turn that finds the
// original gone is told so and goes on.
func TestTheDerivedBlobIsSealedUnderThePartitionsKey(t *testing.T) {
	ctx := context.Background()
	clock := ciphertest.NewClock(t0)
	ciph := cipher.New(ciphertest.NewFake(clock), clock)
	conv := convertertest.NewMemory("memory", nil)
	var h *harness
	sealed := artifact.Seal(memory.NewArtifactStore(), ciph, artifact.HomeScopes(lateSessions{func() *memory.CoordinationStore { return h.coord }}))
	h = newHarness(t, func(c *loop.Config) { c.Artifacts = sealed }, vndChain(conv))
	uploader := domain.ParticipantScope("care", "okta|ana")
	src, err := sealed.PutUnder(ctx, uploader, h.ses.ID, vnd, []byte("alpha beta"), "okta|ana", t0)
	require.NoError(t, err)

	h.gw.plan = []reply{{text: "read"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, attached("look", [2]string{src.Ref, "data.vnd"}))})))
	hs := handles(t, firstUser(h))
	require.Len(t, hs, 1)
	derived := hs[0].Artifact
	assert.NotEqual(t, src.Ref, derived)

	// the uploader's key is destroyed: the original is gone, the text is not
	require.NoError(t, ciph.Destroy(ctx, uploader))
	_, _, err = sealed.Get(ctx, h.ses.ID, src.Ref)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "file removed: %v", err)
	_, data, err := sealed.Get(ctx, h.ses.ID, derived)
	require.NoError(t, err, "derived text outlives the file")
	assert.Equal(t, "converted: alpha beta", string(data))

	// a replay after the removal still reads the text, and converts nothing
	items := h.journaled()
	h2 := newHarness(t, func(c *loop.Config) { c.Artifacts = sealed }, vndChain(conv))
	tc := h2.crashed(string(mustJSONOf(items[:len(items)-1])))
	h2.gw.plan = []reply{{text: "still here"}}
	h2.run(h2.request(tc))
	assert.Equal(t, 1, conv.Count())
	assert.Contains(t, string(mustJSONOf(h2.gw.requests()[0].Items)), "converted: alpha beta")
}

// lateSessions reads a session row from the harness's store, once it exists.
type lateSessions struct {
	coord func() *memory.CoordinationStore
}

func (l lateSessions) GetSession(ctx context.Context, id string) (domain.Session, error) {
	return l.coord().GetSession(ctx, id)
}
