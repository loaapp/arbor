package domain_test

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestAnEmbedRequestIsCheckedBeforeAnythingIsSent(t *testing.T) {
	ok := domain.EmbedRequest{Inputs: []string{"a chunk", "another"}, Kind: domain.EmbedQuery, Dimensions: 256}
	require.NoError(t, ok.Validate())
	require.NoError(t, domain.EmbedRequest{Inputs: []string{"x"}}.Validate(), "no kind is a document, no dimensions the model's own")

	cases := []struct {
		name  string
		req   domain.EmbedRequest
		field string
	}{
		{"no inputs", domain.EmbedRequest{}, "inputs"},
		{"an empty input", domain.EmbedRequest{Inputs: []string{"fine", ""}}, "inputs[1]"},
		{"a blank input", domain.EmbedRequest{Inputs: []string{" \n\t "}}, "inputs[0]"},
		{"too many inputs", domain.EmbedRequest{Inputs: make([]string, domain.MaxEmbedInputs+1)}, "inputs"},
		{"an unknown kind", domain.EmbedRequest{Inputs: []string{"x"}, Kind: "passage"}, "kind"},
		{"negative dimensions", domain.EmbedRequest{Inputs: []string{"x"}, Dimensions: -1}, "dimensions"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.req.Validate()
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
			e := domain.As(err)
			require.NotNil(t, e)
			var fields []string
			for _, d := range e.Details {
				fields = append(fields, d.Field)
			}
			assert.Contains(t, fields, tc.field)
		})
	}

	full := make([]string, domain.MaxEmbedInputs)
	for i := range full {
		full[i] = "x"
	}
	assert.NoError(t, domain.EmbedRequest{Inputs: full}.Validate(), "the maximum itself is allowed")
}

func TestVectorsAreCheckedAgainstWhatWasAsked(t *testing.T) {
	v := func(n int) []float32 { return make([]float32, n) }
	dim, err := domain.CheckEmbedding([][]float32{v(4), v(4)}, 2, 0)
	require.NoError(t, err)
	assert.Equal(t, 4, dim)

	dim, err = domain.CheckEmbedding([][]float32{v(8)}, 1, 8)
	require.NoError(t, err)
	assert.Equal(t, 8, dim)

	for name, tc := range map[string]struct {
		vs      [][]float32
		n, dims int
		says    string
	}{
		"fewer vectors than inputs":   {[][]float32{v(4)}, 2, 0, "1 vectors for 2 inputs"},
		"an empty vector":             {[][]float32{v(0)}, 1, 0, "empty"},
		"vectors of two dimensions":   {[][]float32{v(4), v(5)}, 2, 0, "dimension"},
		"not the dimensions asked":    {[][]float32{v(4)}, 1, 8, "asked for 8"},
		"a value that is not a float": {[][]float32{{1, float32(math.NaN())}}, 1, 0, "not finite"},
		"an infinite value":           {[][]float32{{float32(math.Inf(1))}}, 1, 0, "not finite"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := domain.CheckEmbedding(tc.vs, tc.n, tc.dims)
			require.Error(t, err)
			assert.Contains(t, strings.ToLower(err.Error()), tc.says)
		})
	}
}

func TestAnEmbedResultIsCheckedAgainstItsRequest(t *testing.T) {
	req := domain.EmbedRequest{Inputs: []string{"a", "b"}, Dimensions: 2}
	good := domain.EmbedResult{Vectors: [][]float32{{1, 0}, {0, 1}}, Dim: 2, Model: "m"}
	require.NoError(t, good.Check(req))

	wrong := good
	wrong.Dim = 3
	err := wrong.Check(req)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInternal), "an embedder that lies about its result is a fault of the embedder's: %v", err)

	short := domain.EmbedResult{Vectors: [][]float32{{1, 0}}, Dim: 2}
	assert.Error(t, short.Check(req))
}
