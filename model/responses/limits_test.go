package responses_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/responses"
)

// The provider's size limits are the ones its public documentation states,
// and zero where it states none (docs/2026-12-26-design-attachments.md §6.1).
func TestTheStatedSizeLimits(t *testing.T) {
	p, err := responses.New(model.Endpoint{BaseURL: "http://x/v1"})
	require.NoError(t, err)
	c := p.Capabilities()
	// OpenAI states no per-image size (512 MB a request), and 50 MB a file
	assert.Zero(t, c.MaxImageBytes)
	assert.Equal(t, int64(50_000_000), c.MaxFileBytes)
}
