package anthropic_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The parts the loop resolves an attachment to (docs/2026-12-26-design-attachments.md
// §6.1): an image as an image block with a base64 source, a PDF as a document
// block, the text already a text part; the cache breakpoint on the last of
// them; in a tool result the same blocks.
func attachmentItem() domain.Item {
	mark := &domain.PromptCacheBreakpoint{Mode: "explicit"}
	return domain.Item{Type: domain.ItemMessage, Role: domain.RoleUser, Content: domain.Parts(
		domain.Part{Type: domain.PartInputText, Text: "what are these?"},
		domain.Part{Type: domain.PartInputImage, Image: json.RawMessage(`"data:image/png;base64,iVBORw0="`)},
		domain.Part{Type: domain.PartInputFile, File: json.RawMessage(`"data:application/pdf;base64,JVBERi0="`), Filename: "report.pdf"},
		domain.Part{Type: domain.PartInputText, Text: "[attachment notes.csv, text/csv, 8 bytes]\na,b\n1,2\n", PromptCacheBreakpoint: mark},
	)}
}

func blocksOf(t *testing.T, body string, message int) []map[string]any {
	t.Helper()
	var req struct {
		Messages []struct {
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &req))
	require.Greater(t, len(req.Messages), message)
	return req.Messages[message].Content
}

func TestAnAttachmentIsMappedToImageDocumentAndTextBlocks(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	generate(t, s.provider(), ask(attachmentItem()))
	blocks := blocksOf(t, s.body(0), 0)
	require.Len(t, blocks, 4)
	assert.Equal(t, "text", blocks[0]["type"])
	assert.Equal(t, "image", blocks[1]["type"])
	assert.Equal(t, map[string]any{"type": "base64", "media_type": "image/png", "data": "iVBORw0="}, blocks[1]["source"])
	assert.Equal(t, "document", blocks[2]["type"])
	assert.Equal(t, map[string]any{"type": "base64", "media_type": "application/pdf", "data": "JVBERi0="}, blocks[2]["source"])
	assert.Equal(t, "text", blocks[3]["type"])
	assert.NotNil(t, blocks[3]["cache_control"], "the breakpoint is where the loop put it")
	for _, b := range blocks[:3] {
		assert.Nil(t, b["cache_control"])
	}
}

func TestAFileInAToolResultIsADocumentBlock(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	result := domain.FunctionResultParts("c1", "read", []domain.Part{
		{Type: domain.PartInputText, Text: "the file"},
		{Type: domain.PartInputFile, File: json.RawMessage(`"data:application/pdf;base64,JVBERi0="`), Filename: "a.pdf"},
		{Type: domain.PartInputImage, Image: json.RawMessage(`"data:image/png;base64,iVBORw0="`)},
	})
	generate(t, s.provider(), ask(domain.UserText("read it"), domain.FunctionCall("c1", "read", `{}`), result))
	results := blocksOf(t, s.body(0), 2)
	require.Len(t, results, 1)
	inner, ok := results[0]["content"].([]any)
	require.True(t, ok, "%v", results[0])
	require.Len(t, inner, 3)
	assert.Equal(t, "text", inner[0].(map[string]any)["type"])
	assert.Equal(t, "document", inner[1].(map[string]any)["type"])
	assert.Equal(t, "image", inner[2].(map[string]any)["type"])
}
