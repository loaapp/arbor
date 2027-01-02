// Package embedtest is the contract suite of domain.Embedder
// (docs/2026-12-26-design-embeddings.md §12.1): the same checks for the
// gateway's embedder, the scripted one, an embedder's own (a local model, a
// vendor's SDK) and a live server. A suite is a function of a Harness that
// builds a fresh embedder, as coordtest and auth/authtest are; an embedder
// that passes it is one the search code may hold.
package embedtest

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Harness is the embedder under test and what the suite may ask of it.
type Harness struct {
	Embedder domain.Embedder
	// Dim is the dimension the embedder answers; 0 when it is not known in
	// advance (the suite then only requires it stable).
	Dim int
	// Deterministic says the same text embeds to the same vector whatever
	// else is in the batch, so the suite can tell a vector's place in a
	// batch by embedding it alone. A model server's floating point is
	// nearly, never exactly, that: a live embedder leaves it false.
	Deterministic bool
	// Dimensions is a non-zero EmbedRequest.Dimensions the embedder honours;
	// 0 when it has no such knob.
	Dimensions int
	// Long is an input the embedder must refuse as req.invalid, and
	// LongLimit a piece of text its reason must carry (the limit); both ""
	// when the embedder truncates or has no stated limit (the suite skips it).
	Long      string
	LongLimit string
}

// Run is the contract, one subtest per clause. build returns a fresh Harness
// each time.
func Run(t *testing.T, build func(t *testing.T) Harness) {
	t.Helper()
	ctx := context.Background()

	t.Run("a batch comes back in order, one vector an input", func(t *testing.T) {
		h := build(t)
		inputs := []string{"the quick brown fox", "pack my box with five dozen liquor jugs", "arbor", "a fourth text, longer than the rest, about trees"}
		res, err := h.Embedder.Embed(ctx, domain.EmbedRequest{Inputs: inputs, Kind: domain.EmbedDocument})
		require.NoError(t, err)
		require.Len(t, res.Vectors, len(inputs))
		require.NoError(t, res.Check(domain.EmbedRequest{Inputs: inputs}))
		if h.Deterministic {
			for i, in := range inputs {
				alone, err := h.Embedder.Embed(ctx, domain.EmbedRequest{Inputs: []string{in}, Kind: domain.EmbedDocument})
				require.NoError(t, err)
				assert.Equal(t, alone.Vectors[0], res.Vectors[i], "input %d is where it was put", i)
			}
		}
	})

	t.Run("the dimension is stable and stated", func(t *testing.T) {
		h := build(t)
		a, err := h.Embedder.Embed(ctx, domain.EmbedRequest{Inputs: []string{"one"}})
		require.NoError(t, err)
		b, err := h.Embedder.Embed(ctx, domain.EmbedRequest{Inputs: []string{"two words", "three little words"}})
		require.NoError(t, err)
		require.NoError(t, a.Check(domain.EmbedRequest{Inputs: []string{"one"}}))
		assert.Equal(t, a.Dim, b.Dim, "two calls, one dimension")
		assert.Equal(t, a.Dim, len(a.Vectors[0]))
		assert.NotEmpty(t, a.Model, "the model that answered is named: vectors of two models are never mixed")
		if h.Dim > 0 {
			assert.Equal(t, h.Dim, a.Dim)
		}
	})

	t.Run("a query and a document are both embedded", func(t *testing.T) {
		h := build(t)
		for _, k := range []domain.EmbedKind{domain.EmbedQuery, domain.EmbedDocument, ""} {
			res, err := h.Embedder.Embed(ctx, domain.EmbedRequest{Inputs: []string{"find the trees"}, Kind: k})
			require.NoError(t, err, "kind %q", k)
			require.Len(t, res.Vectors, 1)
		}
	})

	t.Run("dimensions asked for are the dimensions given", func(t *testing.T) {
		h := build(t)
		if h.Dimensions == 0 {
			t.Skip("the embedder has no dimensions knob")
		}
		res, err := h.Embedder.Embed(ctx, domain.EmbedRequest{Inputs: []string{"shorter please"}, Dimensions: h.Dimensions})
		require.NoError(t, err)
		assert.Equal(t, h.Dimensions, res.Dim)
		assert.Len(t, res.Vectors[0], h.Dimensions)
	})

	t.Run("usage is reported", func(t *testing.T) {
		h := build(t)
		res, err := h.Embedder.Embed(ctx, domain.EmbedRequest{Inputs: []string{"count these tokens for me please"}})
		require.NoError(t, err)
		assert.Positive(t, res.Usage.Input, "an embedding's usage is its input tokens")
	})

	t.Run("nothing to embed is refused as req.invalid", func(t *testing.T) {
		h := build(t)
		for name, req := range map[string]domain.EmbedRequest{
			"no inputs":     {},
			"an empty text": {Inputs: []string{"fine", ""}},
			"a blank text":  {Inputs: []string{"  \n "}},
			"too many":      {Inputs: make([]string, domain.MaxEmbedInputs+1)},
		} {
			_, err := h.Embedder.Embed(ctx, req)
			require.Error(t, err, name)
			assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%s: %v", name, err)
		}
	})

	t.Run("an input past the model's limit is refused as req.invalid, naming the limit", func(t *testing.T) {
		h := build(t)
		if h.Long == "" {
			t.Skip("the embedder states no limit")
		}
		_, err := h.Embedder.Embed(ctx, domain.EmbedRequest{Inputs: []string{"short", h.Long}})
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
		e := domain.As(err)
		require.NotNil(t, e)
		assert.NotEmpty(t, e.Reason)
		if h.LongLimit != "" {
			assert.Contains(t, fmt.Sprintf("%s %v", e.Reason, e.Details), h.LongLimit)
		}
	})

	t.Run("a cancelled context is unavailable, not a bad request", func(t *testing.T) {
		h := build(t)
		done, cancel := context.WithCancel(ctx)
		cancel()
		_, err := h.Embedder.Embed(done, domain.EmbedRequest{Inputs: []string{"anyone there"}})
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
		assert.False(t, strings.Contains(err.Error(), "panic"))
	})
}
