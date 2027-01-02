package catalog_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

func acceptingManifest(t *testing.T, types string) domain.Manifest {
	t.Helper()
	raw := json.RawMessage(fmt.Sprintf(`{"app":"care","roots":["front"],"session":{"exposed":["front"]},
	  "agents":{"front":{"modules":{},"accepts":{"types":%s}}}}`, types))
	m, err := domain.ParseManifest(raw)
	require.NoError(t, err)
	return m
}

func attachmentNode() catalog.AttachmentNode {
	return catalog.AttachmentNode{
		API: func(api string) (catalog.AttachmentAPI, bool) {
			switch api {
			case "anthropic", "responses":
				return catalog.AttachmentAPI{Images: true, Files: true}, true
			case "chat":
				return catalog.AttachmentAPI{Images: true}, true
			case "text":
				return catalog.AttachmentAPI{}, true
			}
			return catalog.AttachmentAPI{}, false
		},
	}
}

func onAPI(api string, fallbacks ...string) domain.AppSettings {
	cfg := domain.ModelConfig{Model: "m", API: api}
	for _, f := range fallbacks {
		cfg.Fallbacks = append(cfg.Fallbacks, domain.ModelConfig{Model: "f", API: f})
	}
	return domain.AppSettings{App: "care", Model: &cfg}
}

func withCeiling(s domain.AppSettings, types ...string) domain.AppSettings {
	s.Attachments = &domain.AttachmentSettings{Types: types}
	return s
}

// The revision check refuses a declaration the app's model cannot take: one
// detail per declared type, naming the agent, the type and the candidate.
func TestTheRevisionCheckRefusesADeclarationTheModelCannotTake(t *testing.T) {
	cases := []struct {
		name     string
		types    string
		settings domain.AppSettings
		node     catalog.AttachmentNode
		code     string // "" passes
		names    []string
	}{
		{"an image on a text-only model with no converter", `["image/png"]`, onAPI("text"), attachmentNode(), domain.DetailModelCannotTake, []string{"front", "image/png", "text"}},
		{"a PDF on a model without files and no converter", `["application/pdf"]`, onAPI("chat"), attachmentNode(), domain.DetailModelCannotTake, []string{"front", "application/pdf", "chat"}},
		{"a type outside the ceiling", `["image/svg+xml"]`, onAPI("anthropic"), attachmentNode(), domain.DetailCeiling, []string{"front", "image/svg+xml"}},
		{"a family that covers a refused type", `["image/*"]`, onAPI("text"), attachmentNode(), domain.DetailModelCannotTake, []string{"front", "image/*", "image/png"}},
		{"a family with nothing of it on the ceiling", `["audio/*"]`, onAPI("anthropic"), attachmentNode(), domain.DetailCeiling, []string{"front", "audio/*"}},
		{"a fallback that cannot take it", `["application/pdf"]`, onAPI("anthropic", "chat"), attachmentNode(), domain.DetailModelCannotTake, []string{"front", "chat"}},
		{"a PDF on chat says a converter is not used for it yet", `["application/pdf"]`, onAPI("chat"), attachmentNode(), domain.DetailModelCannotTake, []string{"converter for application/pdf is not used yet"}},
		{"images on chat", `["image/*"]`, onAPI("chat"), attachmentNode(), "", nil},
		{"everything on anthropic", `["image/*","application/pdf","text/plain"]`, onAPI("anthropic", "responses"), attachmentNode(), "", nil},
		{"a type the loop converts itself passes on a text-only model", `["application/x-ndjson"]`, withCeiling(onAPI("text"), "application/x-ndjson"), attachmentNode(), "", nil},
		{"text on a text-only model", `["text/plain","text/csv"]`, onAPI("text"), attachmentNode(), "", nil},
		{"a model the node does not know is not checked", `["application/pdf"]`, onAPI("elsewhere"), attachmentNode(), "", nil},
		{"no model named is not checked", `["application/pdf"]`, domain.AppSettings{App: "care"}, attachmentNode(), "", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := catalog.AttachmentDetails(acceptingManifest(t, c.types), c.settings, c.node)
			if c.code == "" {
				assert.Empty(t, got)
				return
			}
			require.Len(t, got, 1, "%+v", got)
			assert.Equal(t, c.code, got[0].Code)
			assert.Contains(t, got[0].Field, "agents.front.accepts.types[")
			for _, n := range c.names {
				assert.Contains(t, got[0].Message, n)
			}
		})
	}
}

// The ceiling is the node's attachments.types in force: a widened list
// admits a type the default leaves out.
func TestTheCeilingIsTheSettingsListInForce(t *testing.T) {
	m := acceptingManifest(t, `["application/x-ndjson"]`)
	s := onAPI("anthropic")
	assert.Len(t, catalog.AttachmentDetails(m, s, attachmentNode()), 1)
	s.Attachments = &domain.AttachmentSettings{Types: []string{"application/x-ndjson"}}
	assert.Empty(t, catalog.AttachmentDetails(m, s, attachmentNode()))
}

// An agent that declares nothing is not checked, and the refusal reaches the
// publish: CheckRevision blocks with the details, req.invalid.settings.
func TestCheckRevisionBlocksOnTheAttachmentDetails(t *testing.T) {
	m := acceptingManifest(t, `["image/png"]`)
	check := catalog.CheckRevision(nil, m, onAPI("text"), nil, nil, catalog.WithAttachments(attachmentNode()))
	require.Len(t, check.Blocking, 1)
	err := check.Err()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidSettings))
	assert.Empty(t, catalog.CheckRevision(nil, m, onAPI("text"), nil, nil).Blocking, "no node knowledge, no check")
	none, err := domain.ParseManifest(json.RawMessage(`{"app":"care","roots":["front"],"session":{"exposed":["front"]},"agents":{"front":{"modules":{}}}}`))
	require.NoError(t, err)
	assert.Empty(t, catalog.AttachmentDetails(none, onAPI("text"), attachmentNode()))
}
