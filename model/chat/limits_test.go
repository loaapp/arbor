package chat_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/chat"
)

// The provider's size limits are the ones its public documentation states,
// and zero where it states none (docs/2026-12-26-design-attachments.md §6.1).
func TestTheStatedSizeLimits(t *testing.T) {
	p, err := chat.New(model.Endpoint{BaseURL: "http://x/v1"})
	require.NoError(t, err)
	c := p.Capabilities()
	// an OpenAI-compatible endpoint: no limit is stated for an image and no file is carried
	assert.Zero(t, c.MaxImageBytes)
	assert.Zero(t, c.MaxFileBytes)
}
