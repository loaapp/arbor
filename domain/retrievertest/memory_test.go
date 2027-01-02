package retrievertest_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/retrievertest"
)

func TestMemoryHoldsTheContract(t *testing.T) {
	retrievertest.Run(t, func(t *testing.T) retrievertest.Harness {
		m := retrievertest.NewMemory()
		return retrievertest.Harness{Retriever: m, SetDown: m.SetDown, FailNext: m.FailNext, FailNextAfterApply: m.FailNextAfterApply}
	})
}

// narrow is a backend that answers fewer modes than Memory, as a hosted one
// does: it proves the suite asks a backend only what its Caps claim.
type narrow struct {
	*retrievertest.Memory
	caps domain.RetrieverCaps
}

func (n narrow) Caps() domain.RetrieverCaps { return n.caps }

func (n narrow) Search(ctx context.Context, q domain.Query) ([]domain.Match, error) {
	c := n.caps
	if q.Mode == domain.ModeLexical && !c.Lexical || q.Mode == domain.ModeVector && !c.Vector || q.Mode == domain.ModeHybrid && !c.Hybrid {
		return nil, domain.Invalid("this backend does not answer that mode")
	}
	if !c.TextIn {
		q.Text = ""
	}
	if !c.VectorIn {
		q.Vector = nil
	}
	return n.Memory.Search(ctx, q)
}

func (n narrow) Upsert(ctx context.Context, ns domain.Namespace, docs []domain.Doc) (int, error) {
	out := make([]domain.Doc, len(docs))
	for i, d := range docs {
		if !n.caps.TextIn {
			d.Text = ""
		}
		if !n.caps.VectorIn {
			d.Vector = nil
		}
		out[i] = d
	}
	return n.Memory.Upsert(ctx, ns, out)
}

func TestAVectorOnlyBackendHoldsTheContract(t *testing.T) {
	retrievertest.Run(t, func(t *testing.T) retrievertest.Harness {
		m := retrievertest.NewMemory()
		c := m.Caps()
		c.Lexical, c.Hybrid, c.TextIn = false, false, false
		return retrievertest.Harness{Retriever: narrow{m, c}}
	})
}

func TestALexicalOnlyBackendHoldsTheContract(t *testing.T) {
	retrievertest.Run(t, func(t *testing.T) retrievertest.Harness {
		m := retrievertest.NewMemory()
		c := m.Caps()
		c.Vector, c.Hybrid, c.VectorIn = false, false, false
		return retrievertest.Harness{Retriever: narrow{m, c}}
	})
}

func TestMemoryDeclaresWhatItDoes(t *testing.T) {
	c := retrievertest.NewMemory().Caps()
	assert.True(t, c.Lexical && c.Vector && c.Hybrid && c.TextIn && c.VectorIn && c.Filter)
	assert.Equal(t, domain.EncryptionNode, c.Encryption)
}

func TestMemoryCountsEveryCallAndServesAgainAfterTheFailures(t *testing.T) {
	m := retrievertest.NewMemory()
	ns, _ := domain.NewNamespace("care", "blue", "notes")
	m.FailNext(2)
	for i := 0; i < 2; i++ {
		_, err := m.Count(context.Background(), ns, nil)
		require.True(t, domain.HasCode(err, domain.CodeUnavailable))
	}
	_, err := m.Count(context.Background(), ns, nil)
	require.NoError(t, err)
	assert.Equal(t, 3, m.Calls())
}

func TestAnEmptiedNamespaceTakesVectorsOfAnotherDimension(t *testing.T) {
	m := retrievertest.NewMemory()
	ctx := context.Background()
	ns, _ := domain.NewNamespace("care", "blue", "notes")
	_, err := m.Upsert(ctx, ns, []domain.Doc{{ID: "a", Vector: []float32{1, 0, 0}, Hash: "h"}})
	require.NoError(t, err)
	_, err = m.Upsert(ctx, ns, []domain.Doc{{ID: "b", Vector: []float32{1, 0}, Hash: "h"}})
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a namespace has one dimension")
	_, err = m.Delete(ctx, ns, domain.Selector{All: true})
	require.NoError(t, err)
	_, err = m.Upsert(ctx, ns, []domain.Doc{{ID: "b", Vector: []float32{1, 0}, Hash: "h"}})
	require.NoError(t, err, "a model change starts from an empty namespace")
	ms, err := m.Search(ctx, domain.Query{Namespace: ns, Mode: domain.ModeVector, Vector: []float32{1, 0}})
	require.NoError(t, err)
	assert.Equal(t, "b", ms[0].ID)
}

func TestADocumentWithoutAVectorIsLexicalOnly(t *testing.T) {
	m := retrievertest.NewMemory()
	ctx := context.Background()
	ns, _ := domain.NewNamespace("care", "blue", "notes")
	_, err := m.Upsert(ctx, ns, []domain.Doc{
		{ID: "pending", Text: "harbour pilot", Hash: "1"},
		{ID: "ready", Text: "sailor aboard", Vector: []float32{1, 0, 0}, Hash: "2"},
	})
	require.NoError(t, err)
	v, _ := m.Search(ctx, domain.Query{Namespace: ns, Mode: domain.ModeVector, Vector: []float32{1, 0, 0}})
	assert.Len(t, v, 1, "a chunk not yet embedded is not in the vector list")
	h, err := m.Search(ctx, domain.Query{Namespace: ns, Mode: domain.ModeHybrid, Text: "pilot", Vector: []float32{1, 0, 0}})
	require.NoError(t, err)
	ids := []string{h[0].ID, h[1].ID}
	assert.ElementsMatch(t, []string{"pending", "ready"}, ids, "the fusion handles a chunk absent from the vector list with no special case")
	// it gets its vector: the same id, another hash
	_, err = m.Upsert(ctx, ns, []domain.Doc{{ID: "pending", Text: "harbour pilot", Vector: []float32{0.9, 0.1, 0}, Hash: "3"}})
	require.NoError(t, err)
	v, _ = m.Search(ctx, domain.Query{Namespace: ns, Mode: domain.ModeVector, Vector: []float32{1, 0, 0}})
	assert.Len(t, v, 2)
}
