package arbor_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/fusetest"
	"github.com/loaapp/arbor/domain/retrievertest"
)

// The pluggable seams of search by meaning (docs/2026-12-26-design-embeddings.md
// §12): the node holds the retriever and the fuser an embedder gave it, and
// the modules read them from there (waves E3 and E6).

func TestANodeWithNoRetrieverHasNoneAndTheDefaultFuser(t *testing.T) {
	n := arbortest.New(t)
	assert.Nil(t, n.App.Retriever, "the built-in retriever is the module's own chunk table (E3); the root holds one only when it is given")
	assert.Equal(t, domain.DefaultFuser(), n.App.Fuser)
}

func TestWithRetrieverAndWithFuserReplaceTheSeams(t *testing.T) {
	m := retrievertest.NewMemory()
	f := &fusetest.Failing{}
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithRetriever(m), arbor.WithFuser(f)))
	assert.Same(t, m, n.App.Retriever)
	assert.Same(t, f, n.App.Fuser)

	// and what the node holds is the same value, usable as given
	ns, err := domain.NewNamespace("care", "blue", "notes")
	require.NoError(t, err)
	_, err = n.App.Retriever.Upsert(context.Background(), ns, []domain.Doc{{ID: "a", Vector: []float32{1, 0}, Hash: "h"}})
	require.NoError(t, err)
	assert.Equal(t, 1, m.Calls())
}

func TestNilOptionsKeepTheDefaults(t *testing.T) {
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithRetriever(nil), arbor.WithFuser(nil)))
	assert.Nil(t, n.App.Retriever)
	assert.Equal(t, domain.DefaultFuser(), n.App.Fuser)
}
