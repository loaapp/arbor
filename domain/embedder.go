package domain

import (
	"context"
	"fmt"
	"math"
	"strings"
)

// Embedder turns texts into vectors (docs/2026-12-26-design-embeddings.md
// §12.1). It is the seam search holds for meaning: the default is the model
// gateway's (model/gateway.NewEmbedder, which resolves the endpoint,
// admits, breaks, prices and falls back as it does for a chat call), and an
// embedder of Arbor brings its own (a local model, a vendor's SDK, Bedrock's
// InvokeModel) with arbor.WithEmbedder, which replaces the gateway for
// embeddings alone: chat is untouched.
//
// Embed answers one vector for each input, in the order of the inputs, all of
// one dimension (EmbedResult.Check holds a result to that). A request that
// cannot be served as asked is req.invalid (an empty input, an input past
// the model's window: the reason names the limit); an embedder that cannot be
// reached, or refuses for its own reasons, is unavailable (retryable) or a
// limit (limit.budget, limit.rate); a done context is unavailable, never
// req.invalid. embedtest.Run is the contract.
type Embedder interface {
	Embed(ctx context.Context, req EmbedRequest) (EmbedResult, error)
}

// MaxEmbedInputs is the most inputs one request carries, the bound OpenAI's
// API states and the servers that speak its shape keep. A caller with more
// batches them.
const MaxEmbedInputs = 2048

// EmbedKind says what a text is for, since several models embed a query and
// a document differently (a prefix, a second tower).
type EmbedKind string

const (
	// EmbedDocument is text to be found: a chunk of a source. It is the
	// default when a request names no kind.
	EmbedDocument EmbedKind = "document"
	// EmbedQuery is text that searches.
	EmbedQuery EmbedKind = "query"
)

// EmbedRequest is a batch of texts to embed.
type EmbedRequest struct {
	Inputs []string
	Kind   EmbedKind // "" is EmbedDocument
	// Dimensions asks for vectors of this width from a model that can give
	// it (OpenAI's text-embedding-3 family, shortened by the model itself);
	// 0 is the model's own. An embedder that cannot honour it refuses the
	// request or says so in the result's Dim, which Check compares.
	Dimensions int
}

// Validate is the request's shape, checked before anything is sent to a
// model: at least one input and at most MaxEmbedInputs, none empty or blank,
// a known kind, no negative dimensions. A failure is req.invalid whose
// details name the fields (inputs, inputs[3], kind, dimensions).
func (r EmbedRequest) Validate() error {
	var ds []Detail
	switch {
	case len(r.Inputs) == 0:
		ds = append(ds, FieldDetail("inputs", "required", "at least one text to embed"))
	case len(r.Inputs) > MaxEmbedInputs:
		ds = append(ds, FieldDetail("inputs", "max_items", fmt.Sprintf("at most %d texts in one request, got %d", MaxEmbedInputs, len(r.Inputs))))
	}
	for i, in := range r.Inputs {
		if len(ds) >= 8 {
			break
		}
		if strings.TrimSpace(in) == "" {
			ds = append(ds, FieldDetail(fmt.Sprintf("inputs[%d]", i), "required", "a text to embed is not empty"))
		}
	}
	switch r.Kind {
	case "", EmbedDocument, EmbedQuery:
	default:
		ds = append(ds, FieldDetail("kind", "enum", fmt.Sprintf("%q is not a kind: document or query", r.Kind)))
	}
	if r.Dimensions < 0 {
		ds = append(ds, FieldDetail("dimensions", "min", "dimensions are not negative"))
	}
	if len(ds) == 0 {
		return nil
	}
	return Invalid("the embedding request is not valid", ds...)
}

// EmbedResult is what an embedder answers.
type EmbedResult struct {
	// Vectors are one to each input, in the order of the inputs.
	Vectors [][]float32
	// Model is the model that answered as its provider names it: vectors of
	// two models are never mixed in one index, so the name travels with them.
	Model string
	// Dim is the width of every vector.
	Dim int
	// Usage is what the call used: an embedding has input tokens only.
	Usage Usage
	// Cost is what it cost: a provider's figure, a price the settings
	// state, or a sheet's; unpriced when none knew, and unpriced is not zero.
	Cost Cost
}

// Check holds a result to its request: a vector to each input, all of one
// width, the width the request asked for when it asked, Dim the width they
// have, every value finite. It returns an internal error: a result that
// fails is a fault of the embedder's, not of the caller's.
func (r EmbedResult) Check(req EmbedRequest) error {
	dim, err := CheckEmbedding(r.Vectors, len(req.Inputs), req.Dimensions)
	if err != nil {
		return Internal("the embedder's result does not fit its request", err)
	}
	if r.Dim != dim {
		return Internal("the embedder's result does not fit its request", fmt.Errorf("it says %d dimensions and its vectors have %d", r.Dim, dim))
	}
	return nil
}

// CheckEmbedding holds vectors to what was asked: n of them, none empty, all
// of one width, that of dims when dims is not 0, every value finite. It
// returns the width. The model gateway holds a provider's answer to it before
// trusting it, and an embedder's result is held to it by EmbedResult.Check.
func CheckEmbedding(vectors [][]float32, n, dims int) (dim int, err error) {
	if len(vectors) != n {
		return 0, fmt.Errorf("%d vectors for %d inputs", len(vectors), n)
	}
	for i, v := range vectors {
		switch {
		case len(v) == 0:
			return 0, fmt.Errorf("vector %d is empty", i)
		case i == 0:
			dim = len(v)
		case len(v) != dim:
			return 0, fmt.Errorf("vector %d has %d dimensions and vector 0 has %d: the dimension is not stable", i, len(v), dim)
		}
		for _, x := range v {
			if f := float64(x); math.IsNaN(f) || math.IsInf(f, 0) {
				return 0, fmt.Errorf("vector %d holds a value that is not finite", i)
			}
		}
	}
	if dims != 0 && dim != dims {
		return 0, fmt.Errorf("asked for %d dimensions, got %d", dims, dim)
	}
	return dim, nil
}
