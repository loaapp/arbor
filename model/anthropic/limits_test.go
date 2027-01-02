package anthropic_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/anthropic"
)

// The provider's size limits are the ones its public documentation states,
// and zero where it states none (docs/2026-12-26-design-attachments.md §6.1).
func TestTheStatedSizeLimits(t *testing.T) {
	p, err := anthropic.New(model.Endpoint{BaseURL: "http://x/v1"})
	require.NoError(t, err)
	c := p.Capabilities()
	// 10 MB per image, base64-encoded, on the Claude API (vision guide): 7,500,000 bytes of file;
	// its PDF limit is stated on the request (128 MB), not per file
	assert.Equal(t, int64(7_500_000), c.MaxImageBytes)
	assert.Zero(t, c.MaxFileBytes)
}
