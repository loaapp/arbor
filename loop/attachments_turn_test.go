package loop_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// What the model is handed of an attachment, for the turn
// (docs/2026-12-26-design-attachments.md §6.2): the bytes on every call of the
// turn it arrived in, one index line after it, and read brings the bytes back.

// fakePNG is n bytes that are the same every time.
func fakePNG(n int) []byte {
	b := make([]byte, n)
	copy(b, "\x89PNG\r\n\x1a\n")
	for i := 8; i < n; i++ {
		b[i] = byte(i * 7)
	}
	return b
}

func dataURL(mime string, b []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b)
}

// attached is a user message naming blobs: {ref, name} each.
func attached(text string, files ...[2]string) string {
	var list []map[string]string
	for _, f := range files {
		list = append(list, map[string]string{"ref": f[0], "name": f[1]})
	}
	return string(mustJSONOf(map[string]any{"text": text, "attachments": list}))
}

func mustJSONOf(v any) []byte { b, _ := json.Marshal(v); return b }

// partsOf is a message item's parts.
func partsOf(it domain.Item) []domain.Part { return it.Content.Parts }

// imageURL is an input_image part's data URL ("" for any other part).
func imageURL(p domain.Part) string {
	var s string
	if p.Type == domain.PartInputImage && json.Unmarshal(p.Image, &s) == nil {
		return s
	}
	return ""
}

// lookTool is read as the artifacts module answers it for an image: a result
// of parts, the file by its handle.
func lookTool(scope, ref, mime string) domain.LoopTool {
	return domain.LoopTool{Name: "look", Description: "shows a file", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return json.Marshal(map[string]any{"parts": []map[string]any{
				{"type": "input_text", "text": "the file"},
				{"type": "input_image", "image": map[string]any{"artifact": ref, "scope": scope, "mime": mime}},
			}})
		}}
}

func TestAttachmentBytesRideEveryCallOfTheTurnAndAnIndexEntryFollows(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts })
	ctx := context.Background()
	png := fakePNG(2000)
	photo, err := arts.Put(ctx, h.ses.ID, "image/png", png, "u1", t0)
	require.NoError(t, err)

	// turn one: two model calls (a tool round between them)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, {text: "a kitten"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, attached("what is this?", [2]string{photo.Ref, "photo.png"}))})))
	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	for i, req := range reqs {
		parts := partsOf(req.Items[0])
		require.Len(t, parts, 2, "call %d: the text, then the file", i)
		assert.Contains(t, parts[0].Text, "[attachment photo.png: image/png, 2000 bytes, ref "+photo.Ref+", turn 3]")
		assert.Equal(t, dataURL("image/png", png), imageURL(parts[1]), "call %d carries the bytes", i)
		require.NotNil(t, parts[1].PromptCacheBreakpoint, "the cache breakpoint sits on the turn's last attachment")
	}
	// the prefix the provider caches is the same bytes on both calls
	assert.Equal(t, string(mustJSONOf(reqs[0].Items[0])), string(mustJSONOf(reqs[1].Items[0])), "the message is byte-identical across the turn's calls")

	// the journal holds the handle and never the bytes
	journal, _ := json.Marshal(h.journaled())
	assert.Contains(t, string(journal), photo.Ref)
	assert.NotContains(t, string(journal), "base64")

	// turn two: the file is one index line; look(ref) brings the bytes back
	h.commitCheckpoints()
	h.gw.plan = []reply{{calls: []domain.Item{call("c2", "look", `{}`)}}, {text: "still a kitten"}}
	h.run(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"and again?"}`)}, lookTool(h.ses.ID, photo.Ref, "image/png")))
	reqs = h.gw.requests()
	require.Len(t, reqs, 4)
	first := reqs[2].Items[0]
	require.Len(t, partsOf(first), 1, "the earlier turn's file is no part: its index line is in the text")
	assert.Contains(t, first.Text(), "[attachment photo.png: image/png, 2000 bytes, ref "+photo.Ref+", turn 3]")
	assert.NotContains(t, string(mustJSONOf(reqs[2].Items)), "base64")
	// read(ref) is a result of parts; the turn it answers in carries the bytes
	var result domain.Item
	for _, it := range reqs[3].Items {
		if it.Kind() == domain.ItemFunctionCallResult {
			result = it
		}
	}
	var got []domain.Part
	require.NoError(t, json.Unmarshal(result.Output, &got))
	require.Len(t, got, 2)
	assert.Equal(t, dataURL("image/png", png), imageURL(got[1]), "recalled, the bytes are back for the turn")
	assert.Equal(t, string(mustJSONOf(reqs[2].Items[0])), string(mustJSONOf(reqs[3].Items[0])), "and the prefix did not move within the turn")

	// turn three: the recalled image is an index line too
	h.commitCheckpoints()
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(3, domain.KindUserMsg, `{"text":"thanks"}`)})))
	last := h.gw.requests()[4]
	assert.NotContains(t, string(mustJSONOf(last.Items)), "base64")
	var older string
	for _, it := range last.Items {
		if it.Kind() == domain.ItemFunctionCallResult {
			older = it.OutputText()
		}
	}
	assert.Contains(t, older, "from an earlier turn")
	assert.Contains(t, older, photo.Ref)
}

// The same turn on two nodes sends the same bytes (a function of the journal
// and the store, nothing else).
func TestAttachmentBytesAreTheSameOnEveryRun(t *testing.T) {
	var seen [2]string
	for i := range seen {
		arts := memory.NewArtifactStore()
		h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts })
		photo, err := arts.Put(context.Background(), h.ses.ID, "image/png", fakePNG(5000), "u1", t0)
		require.NoError(t, err)
		h.gw.plan = []reply{{text: "ok"}}
		h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, attached("look", [2]string{photo.Ref, "p.png"}))})))
		seen[i] = string(mustJSONOf(h.gw.requests()[0].Items))
	}
	assert.Equal(t, seen[0], seen[1])
	assert.Contains(t, seen[0], base64.StdEncoding.EncodeToString(fakePNG(5000)))
}

// A PDF goes as a file part with its name, a text file as text up to the cap,
// a type no provider takes as one line; each for the turn only.
func TestAttachmentsByType(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts })
	h.ses.Params = json.RawMessage(`{"attachments":{"inline_bytes":24}}`)
	ctx := context.Background()
	pdf := []byte("%PDF-1.7 fake body")
	csv := []byte("name,qty\nwidget,3\ngadget,12\nsprocket,7\n")
	short := []byte("a,b\n1,2\n")
	zip := []byte("PK\x03\x04zip")
	pdfArt, _ := arts.Put(ctx, h.ses.ID, "application/pdf", pdf, "u1", t0)
	csvArt, _ := arts.Put(ctx, h.ses.ID, "text/csv", csv, "u1", t0)
	shortArt, _ := arts.Put(ctx, h.ses.ID, "text/csv", short, "u1", t0)
	zipArt, _ := arts.Put(ctx, h.ses.ID, "application/zip", zip, "u1", t0)

	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, attached("all of it",
		[2]string{pdfArt.Ref, "report.pdf"}, [2]string{csvArt.Ref, "sales.csv"}, [2]string{shortArt.Ref, "small.csv"}, [2]string{zipArt.Ref, "bundle.zip"}))})))
	parts := partsOf(h.gw.requests()[0].Items[0])
	require.Len(t, parts, 5)
	assert.Equal(t, domain.PartInputFile, parts[1].Type)
	assert.Equal(t, "report.pdf", parts[1].Filename)
	var url string
	require.NoError(t, json.Unmarshal(parts[1].File, &url))
	assert.Equal(t, dataURL("application/pdf", pdf), url)
	assert.True(t, strings.HasPrefix(parts[2].Text, "[attachment sales.csv, text/csv, 39 bytes]\nname,qty\nwidget,3\ngadget\n[the first 24 of 39 bytes;"), parts[2].Text)
	assert.Contains(t, parts[2].Text, `the first 24 of 39 bytes; read {"ref":"`+csvArt.Ref+`","offset":24} brings the rest`)
	assert.Equal(t, "[attachment small.csv, text/csv, 8 bytes]\na,b\n1,2\n", parts[3].Text, "a file within the cap is whole")
	assert.Contains(t, parts[4].Text, "bundle.zip")
	assert.Contains(t, parts[4].Text, "cannot read this type")
	assert.NotContains(t, parts[4].Text, "PK", "a type no provider takes is never sent")

	// the next turn: only the index lines
	h.commitCheckpoints()
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"next"}`)})))
	old := h.gw.requests()[1].Items[0]
	assert.Len(t, partsOf(old), 1)
	assert.Contains(t, old.Text(), "[attachment report.pdf: application/pdf, 18 bytes, ref "+pdfArt.Ref+", turn 3]")
	assert.NotContains(t, old.Text(), "widget")
}

// A result too large to keep in the window is stored once; the turn that
// produced it reads it whole and later turns read an index entry naming the
// ref (attachments.result_threshold_bytes).
func TestALargeToolResultIsStoredOnceAndIndexedAfterTheTurn(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts })
	h.ses.Params = json.RawMessage(`{"attachments":{"result_threshold_bytes":100}}`)
	big := strings.Repeat("row of the report\n", 20)
	tool := domain.LoopTool{Name: "report", Description: "a report", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return json.Marshal(big)
		}}
	small := domain.LoopTool{Name: "small", Description: "s", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return json.Marshal("tiny")
		}}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "report", `{}`), call("c2", "small", `{}`)}}, {text: "done"}}
	h.run(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"report"}`)}, tool, small))
	second := h.gw.requests()[1]
	var results []string
	for _, it := range second.Items {
		if it.Kind() == domain.ItemFunctionCallResult {
			results = append(results, it.OutputText())
		}
	}
	require.Len(t, results, 2)
	assert.Equal(t, big, results[0], "the turn that produced the result reads it whole")
	assert.Equal(t, "tiny", results[1], "a result under the threshold stays inline")
	listed, err := arts.List(context.Background(), h.ses.ID)
	require.NoError(t, err)
	require.Len(t, listed, 1, "stored once")

	h.commitCheckpoints()
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"again"}`)}, tool, small))
	var indexed string
	for _, it := range h.gw.requests()[2].Items {
		if it.Kind() == domain.ItemFunctionCallResult && it.CallID == "c1" {
			indexed = it.OutputText()
		}
	}
	var ph loop.Placeholder
	require.NoError(t, json.Unmarshal([]byte(indexed), &ph), indexed)
	assert.Equal(t, "tool_result", ph.Kind)
	assert.Equal(t, listed[0].Ref, ph.Ref)
	assert.Equal(t, len(big), ph.Bytes)
	listed, _ = arts.List(context.Background(), h.ses.ID)
	assert.Len(t, listed, 1, "still one: a later turn stores nothing again")
}

// With no pinned threshold a result past 4 KiB is the large one.
func TestTheResultThresholdDefaultsTo4KiB(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts })
	mk := func(n int) domain.LoopTool {
		return domain.LoopTool{Name: fmt.Sprintf("t%d", n), Parameters: json.RawMessage(`{"type":"object"}`),
			Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
				return json.Marshal(strings.Repeat("x", n))
			}}
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("a", "t4096", `{}`), call("b", "t4097", `{}`)}}, {text: "ok"}}
	h.run(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"go"}`)}, mk(4096), mk(4097)))
	listed, _ := arts.List(context.Background(), h.ses.ID)
	assert.Len(t, listed, 1)
	assert.EqualValues(t, 4097, listed[0].Bytes)
}

// A tool's image (the browser's screenshot) is sent on the turn it was made
// in and named by one line after it.
func TestAToolImageIsSentForTheTurnOnly(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts })
	shot, err := arts.Put(context.Background(), "coding~app~outputs", "image/png", fakePNG(300), "coding", t0)
	require.NoError(t, err)
	tool := lookTool("coding~app~outputs", shot.Ref, "image/png")
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "look", `{}`)}}, {text: "seen"}}
	h.run(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"look"}`)}, tool))
	assert.Contains(t, string(mustJSONOf(h.gw.requests()[1].Items)), base64.StdEncoding.EncodeToString(fakePNG(300)))

	h.commitCheckpoints()
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"more"}`)}, tool))
	next := string(mustJSONOf(h.gw.requests()[2].Items))
	assert.NotContains(t, next, "base64")
	assert.Contains(t, next, "from an earlier turn")
}

// A resumed turn (the replay of an attachment message whose blob has gone)
// says the file is unavailable and goes on.
func TestAReplayWithTheBlobGoneReadsUnavailable(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts })
	entry := `[{"type":"message","role":"user","content":[{"type":"input_text","text":"see this\n[attachment p.png: image/png, 9 bytes, ref art_gone, turn 3]"},{"type":"input_image","image":{"artifact":"art_gone","scope":"s1","mime":"image/png","name":"p.png","bytes":9}}]}]`
	tc := h.crashed(entry)
	h.gw.plan = []reply{{text: "sorry"}}
	res := h.run(h.request(tc))
	assert.Equal(t, "sorry", res.Reply)
	items := h.gw.requests()[0].Items
	parts := partsOf(items[0])
	require.Len(t, parts, 2)
	assert.Equal(t, "[attachment p.png: unavailable, ref art_gone]", parts[1].Text)
}

// The exchange the node records names a file by reference, size and digest:
// a turn with a 1 MiB image leaves a record no bigger than its text.
func TestTheExchangeRecordsAReferenceNotTheBytes(t *testing.T) {
	sink := &exchanges{}
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts; c.Exchanges = sink })
	big := fakePNG(1 << 20)
	photo, err := arts.Put(context.Background(), h.ses.ID, "image/png", big, "u1", t0)
	require.NoError(t, err)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, {text: "a kitten"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, attached("what is this?", [2]string{photo.Ref, "big.png"}))})))

	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	assert.Greater(t, len(mustJSONOf(reqs[0].Items)), 1<<20, "the model was sent the bytes")
	require.Len(t, sink.got, 2)
	for i, x := range sink.got {
		assert.Less(t, len(x.Request), 16<<10, "call %d: the record is a reference", i)
		var rec exchangeRequestJSON
		require.NoError(t, json.Unmarshal(x.Request, &rec))
		var first domain.Item
		require.NoError(t, json.Unmarshal(rec.Items[0], &first))
		require.Len(t, first.Content.Parts, 2)
		var ref map[string]any
		require.NoError(t, json.Unmarshal(first.Content.Parts[1].Image, &ref))
		assert.Equal(t, photo.Ref, ref["ref"])
		assert.EqualValues(t, 1<<20, ref["bytes"])
		assert.Len(t, ref["sha256"], 64)
		assert.NotContains(t, string(x.Request), "base64")
	}
	// and the digest the step keeps is of the same reference form
	d := domain.DigestOf(mustMarshal(t, h.checkpoints[0].entries))
	require.NotNil(t, d)
	assert.Len(t, d.ContextHash, 32)
}
