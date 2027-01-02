package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tools/mcp"
)

// An MCP tool's image content is the model's to see (docs/2026-12-26-design-
// attachments.md §8): the node keeps it as a blob of the calling agent's
// session, and the tool's result is parts, the image by its handle, the way
// the browser's screenshot is. The bytes never enter the journal.

// png is the eight bytes every PNG begins with and some more: enough to be the
// type the node sniffs nothing of (it trusts the server's declared type and its
// own list).
var png = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{7}, 100)...)

func imageServer(t *testing.T, data []byte, mime string) *server {
	s := newServer(t)
	s.srv.AddTool(&sdk.Tool{Name: "shot", Description: "a picture", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "here it is"}, &sdk.ImageContent{MIMEType: mime, Data: data}}}, nil
		})
	return s
}

func callShot(t *testing.T, src *mcp.Source) json.RawMessage {
	t.Helper()
	ts, err := src.Tools(context.Background(), agent, []string{"test.*"})
	require.NoError(t, err)
	for _, x := range ts {
		if x.Name == "test.shot" {
			rec := domain.NewToolCallRecorder("call-1")
			rec.Ref = domain.AgentRef{SessionID: "s1", AgentID: "a1"}
			out, err := x.Call(context.Background(), rec, json.RawMessage(`{}`))
			require.NoError(t, err)
			return out
		}
	}
	t.Fatal("no test.shot")
	return nil
}

func sourceWithBlobs(t *testing.T, s *server, blobs domain.ArtifactStore, max int64) *mcp.Source {
	t.Helper()
	src, err := mcp.New([]mcp.Server{{Name: "test", Command: []string{"unused"}}},
		mcp.Options{Dial: s.dial, Clock: memory.NewClock(t0), Blobs: blobs, MaxImageBytes: max})
	require.NoError(t, err)
	t.Cleanup(func() { _ = src.Close() })
	return src
}

func TestAnImageFromAToolIsStoredAndComesBackAsAnImagePart(t *testing.T) {
	blobs := memory.NewArtifactStore()
	out := callShot(t, sourceWithBlobs(t, imageServer(t, png, "image/png"), blobs, 0))

	parts, ok := domain.ToolResultParts(out)
	require.True(t, ok, "the result is parts: %s", out)
	require.Len(t, parts, 2)
	assert.Equal(t, domain.PartInputText, parts[0].Type)
	assert.Equal(t, "here it is", parts[0].Text)
	require.Equal(t, domain.PartInputImage, parts[1].Type)
	var ref domain.ImageRef
	require.NoError(t, json.Unmarshal(parts[1].Image, &ref))
	assert.Equal(t, "s1", ref.Scope, "a blob of the calling agent's session")
	assert.Equal(t, "image/png", ref.MIME)
	assert.Equal(t, int64(len(png)), ref.Bytes)
	assert.Equal(t, domain.ArtifactRef(png), ref.Artifact)
	assert.NotContains(t, string(out), "PNG", "the bytes are not in the result")

	_, got, err := blobs.Get(context.Background(), "s1", ref.Artifact)
	require.NoError(t, err)
	assert.Equal(t, png, got, "the bytes the server sent, whole")
}

func TestAnImageOverTheCapOrOfAnotherTypeIsDescribedNotKept(t *testing.T) {
	for name, tc := range map[string]struct {
		data []byte
		mime string
		max  int64
		want string
	}{
		"over the cap":  {png, "image/png", 50, "over the 50-byte limit"},
		"not an image":  {png, "image/x-icon", 0, "image/x-icon is not a type a model takes"},
		"the default":   {bytes.Repeat([]byte{1}, int(mcp.DefaultMaxImageBytes)+1), "image/png", 0, "over the"},
		"an svg (code)": {[]byte("<svg/>"), "image/svg+xml", 0, "image/svg+xml is not a type a model takes"},
	} {
		t.Run(name, func(t *testing.T) {
			blobs := memory.NewArtifactStore()
			out := callShot(t, sourceWithBlobs(t, imageServer(t, tc.data, tc.mime), blobs, tc.max))
			parts, ok := domain.ToolResultParts(out)
			require.True(t, ok, "%s", out)
			require.Len(t, parts, 2)
			assert.Equal(t, domain.PartInputText, parts[1].Type, "a note in the image's place")
			assert.Contains(t, parts[1].Text, tc.want)
			held, err := blobs.List(context.Background(), "s1")
			require.NoError(t, err)
			assert.Empty(t, held, "nothing kept")
		})
	}
}

func TestANodeWithNoBlobStoreDescribesAnImageAsItAlwaysDid(t *testing.T) {
	out := callShot(t, newSource(t, imageServer(t, png, "image/png"), memory.NewClock(t0)))
	assert.JSONEq(t, `[{"type":"text","text":"here it is"},{"type":"image","mime_type":"image/png","bytes":108}]`, string(out))
}

func TestAStoreThatFailsLeavesTheCallAnswered(t *testing.T) {
	blobs := memory.NewArtifactStore()
	blobs.FailNext("Put", nil)
	out := callShot(t, sourceWithBlobs(t, imageServer(t, png, "image/png"), blobs, 0))
	parts, ok := domain.ToolResultParts(out)
	require.True(t, ok, "%s", out)
	assert.Equal(t, domain.PartInputText, parts[1].Type)
	assert.Contains(t, parts[1].Text, "could not be kept")
}
