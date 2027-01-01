package responses_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// The parts the loop resolves an attachment to (docs/2026-12-26-design-attachments.md
// §6.1): an image as an input_image with a data URL, a PDF as an input_file
// with file_data and its name, text already a text part; the same in a tool
// result.
func TestAnAttachmentIsMappedToImageFileAndTextParts(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	item := domain.Item{Type: domain.ItemMessage, Role: domain.RoleUser, Content: domain.Parts(
		domain.Part{Type: domain.PartInputText, Text: "what are these?"},
		domain.Part{Type: domain.PartInputImage, Image: json.RawMessage(`"data:image/png;base64,iVBORw0="`)},
		domain.Part{Type: domain.PartInputFile, File: json.RawMessage(`"data:application/pdf;base64,JVBERi0="`), Filename: "report.pdf"},
		domain.Part{Type: domain.PartInputText, Text: "[attachment notes.csv, text/csv, 8 bytes]\na,b\n1,2\n"},
	)}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(item)))
	require.NoError(t, err)
	in := s.input(0)
	require.Len(t, in, 1)
	var got struct {
		Content []map[string]any `json:"content"`
	}
	require.NoError(t, json.Unmarshal(in[0], &got))
	require.Len(t, got.Content, 4)
	assert.Equal(t, "input_text", got.Content[0]["type"])
	assert.Equal(t, "input_image", got.Content[1]["type"])
	assert.Equal(t, "data:image/png;base64,iVBORw0=", got.Content[1]["image_url"])
	assert.Equal(t, "input_file", got.Content[2]["type"])
	assert.Equal(t, "data:application/pdf;base64,JVBERi0=", got.Content[2]["file_data"])
	assert.Equal(t, "report.pdf", got.Content[2]["filename"])
	assert.Equal(t, "input_text", got.Content[3]["type"])
}

func TestAFileInAToolResultIsAnInputFile(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	result := domain.FunctionResultParts("c1", "read", []domain.Part{
		{Type: domain.PartInputText, Text: "the file"},
		{Type: domain.PartInputFile, File: json.RawMessage(`"data:application/pdf;base64,JVBERi0="`), Filename: "a.pdf"},
		{Type: domain.PartInputImage, Image: json.RawMessage(`"data:image/png;base64,iVBORw0="`)},
	})
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(domain.UserText("read it"), domain.FunctionCall("c1", "read", `{}`), result)))
	require.NoError(t, err)
	var out struct {
		Output []map[string]any `json:"output"`
	}
	for _, raw := range s.input(0) {
		var it map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &it))
		if string(it["type"]) == `"function_call_output"` {
			require.NoError(t, json.Unmarshal(raw, &out))
		}
	}
	require.Len(t, out.Output, 3)
	assert.Equal(t, "input_text", out.Output[0]["type"])
	assert.Equal(t, "input_file", out.Output[1]["type"])
	assert.Equal(t, "data:application/pdf;base64,JVBERi0=", out.Output[1]["file_data"])
	assert.Equal(t, "a.pdf", out.Output[1]["filename"])
	assert.Equal(t, "input_image", out.Output[2]["type"])
}
