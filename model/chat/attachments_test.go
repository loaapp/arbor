package chat_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// Chat Completions carries an image as a data URL and the text as text. A
// file is not carried (the gateway says it in words before the request gets
// here, model/gateway/uncarried.go, by Capabilities.Files); the provider
// itself still refuses one it is handed.
func TestAnImageAttachmentIsADataURLAndTextIsText(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	item := domain.Item{Type: domain.ItemMessage, Role: domain.RoleUser, Content: domain.Parts(
		domain.Part{Type: domain.PartInputText, Text: "what are these?"},
		domain.Part{Type: domain.PartInputImage, Image: json.RawMessage(`"data:image/png;base64,iVBORw0="`)},
		domain.Part{Type: domain.PartInputText, Text: "[attachment notes.csv, text/csv, 8 bytes]\na,b\n1,2\n"},
	)}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(item)))
	require.NoError(t, err)
	var got struct {
		Messages []struct {
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal([]byte(s.body(0)), &got))
	content := got.Messages[0].Content
	require.Len(t, content, 3)
	assert.Equal(t, "text", content[0]["type"])
	assert.Equal(t, map[string]any{"url": "data:image/png;base64,iVBORw0="}, content[1]["image_url"])
	assert.Equal(t, "[attachment notes.csv, text/csv, 8 bytes]\na,b\n1,2\n", content[2]["text"])
}

func TestAFilePartIsRefusedByChatCompletions(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	item := domain.Item{Type: domain.ItemMessage, Role: domain.RoleUser, Content: domain.Parts(
		domain.Part{Type: domain.PartInputFile, File: json.RawMessage(`"data:application/pdf;base64,JVBERi0="`), Filename: "a.pdf"})}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(item)))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
}
