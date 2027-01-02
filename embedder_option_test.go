package arbor_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/model/scripted"
)

// WithEmbedder hands the node the embedder its search code will hold
// (docs/2026-12-26-design-embeddings.md §12.1); given none, a node has none,
// and search stays lexical.
func TestWithEmbedderHandsTheNodeItsEmbedder(t *testing.T) {
	e := scripted.NewEmbedder()
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithEmbedder(e)))
	assert.Same(t, e, n.App.Embedder)

	assert.Nil(t, arbortest.New(t).App.Embedder, "no embedder unless the embedder of the node gave one")
}
