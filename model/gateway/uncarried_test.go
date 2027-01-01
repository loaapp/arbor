package gateway_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

func attachedRequest() model.Request {
	return model.Request{Items: []domain.Item{
		{Type: domain.ItemMessage, Role: domain.RoleUser, Content: domain.Parts(
			domain.Part{Type: domain.PartInputText, Text: "what are these?"},
			domain.Part{Type: domain.PartInputImage, Image: json.RawMessage(`"data:image/png;base64,iVBORw0="`)},
			domain.Part{Type: domain.PartInputFile, File: json.RawMessage(`"data:application/pdf;base64,JVBERi0="`), Filename: "report.pdf"})},
		domain.FunctionCall("c1", "read", `{}`),
		domain.FunctionResultParts("c1", "read", []domain.Part{
			{Type: domain.PartInputText, Text: "the file"},
			{Type: domain.PartInputFile, File: json.RawMessage(`"data:application/pdf;base64,JVBERi0="`), Filename: "a.pdf"}}),
	}}
}

// A file a candidate's API cannot carry (Chat Completions takes images, no
// files) reaches it as a line saying what it was, in a message and in a tool
// result; what it can carry is sent as it is, and the request the next
// candidate is sent is not touched.
func TestAFileTheCandidateCannotCarryIsSaidInWords(t *testing.T) {
	h := newHarness(t)
	h.c.carries = &model.Capabilities{Tools: true, Streaming: true, Images: true} // Chat Completions
	h.c.plan = []step{{text: "ok"}}
	r := h.run(context.Background(), policyOf("gamma", "chat"), attachedRequest())
	require.NoError(t, r.err)
	got := h.c.request(0).Items
	parts := got[0].Content.Parts
	require.Len(t, parts, 3)
	assert.Equal(t, domain.PartInputImage, parts[1].Type, "the image is carried")
	assert.Equal(t, domain.PartInputText, parts[2].Type)
	assert.Equal(t, "[file report.pdf (application/pdf) was not sent: this model's API carries no files]", parts[2].Text)
	assert.Equal(t, "the file\n[file a.pdf (application/pdf) was not sent: this model's API carries no files]", got[2].OutputText())
	// the caller's request is as it was
	assert.Equal(t, domain.PartInputFile, attachedRequest().Items[0].Content.Parts[2].Type)
}

func TestAFallbackThatCarriesTheFileIsSentItWhole(t *testing.T) {
	h := newHarness(t)
	h.a.carries = &model.Capabilities{Tools: true, Streaming: true, Images: true} // no files
	h.b.carries = &model.Capabilities{Tools: true, Streaming: true, Images: true, Files: true}
	h.a.plan = []step{{err: classed(model.ClassInvalid, 400)}}
	h.b.plan = []step{{text: "ok"}}
	r := h.run(context.Background(), policy(), attachedRequest())
	require.NoError(t, r.err)
	require.Equal(t, 1, h.b.calls())
	sent := h.b.request(0).Items[0].Content.Parts
	assert.Equal(t, domain.PartInputFile, sent[2].Type, "the candidate after the one that could not carry it is sent it whole")
	assert.Equal(t, domain.PartInputText, h.a.request(0).Items[0].Content.Parts[2].Type)
}

func policyOf(model, api string) domain.ModelPolicy {
	return domain.ModelConfig{Model: model, API: api, BaseURL: "http://x/v1"}.Policy()
}
