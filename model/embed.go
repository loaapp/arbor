package model

import (
	"context"
	"encoding/json"

	"github.com/loaapp/arbor/domain"
)

// Embedder is a provider's optional face (docs/2026-12-26-design-embeddings.md
// §1.3, D1): a Provider that also implements it can embed, and the gateway
// asks for the face when a call is an embedding (Gateway.Embed), passing over
// a candidate whose API has none (Anthropic's has no embeddings endpoint).
// Like Generate it never retries, breaks circuits, falls back or prices a
// call: the gateway does, so failure behaviour is the same whatever API
// answers. It returns a *Error for anything the provider or the transport
// reported, and the context's error when the caller cancelled.
type Embedder interface {
	Embed(ctx context.Context, req EmbedRequest) (*EmbedResponse, error)
}

// EmbedRequest is one embedding call to one model: a batch, answered by one
// vector an input.
type EmbedRequest struct {
	Model  string   // the model to ask for; the gateway sets it from the candidate
	Inputs []string // the texts, in order
	// Kind is what the texts are for (domain.EmbedQuery, EmbedDocument, or
	// "" for a document). It is carried for a provider that embeds the two
	// differently; the chat provider's wire (OpenAI's) has no field for it
	// and ignores it.
	Kind domain.EmbedKind
	// Dimensions asks the model for vectors of this width, when it can; 0 is
	// its own. Sent only when set.
	Dimensions int
	// Options are merged into the provider's request body verbatim, last
	// wins: the escape hatch for provider-specific knobs (the candidate's
	// options of its own API).
	Options map[string]json.RawMessage
	// Credentials is whose secrets the call is made with, as for a chat
	// request: the app and partition the candidate's references resolve in.
	// Never sent to a provider.
	Credentials domain.SecretContext
}

// EmbedResponse is a finished embedding call.
type EmbedResponse struct {
	// Model is the model the provider says answered.
	Model string
	// Vectors are one to each input, in the order of the inputs.
	Vectors [][]float32
	// Usage is the call's: Input tokens, as the provider counted them.
	Usage domain.Usage
	// CostMicros is the cost the provider or a gateway in front of it
	// returned, in micro-dollars; nil when it returned none.
	CostMicros *int64

	// What the gateway adds, as on a Response: the candidate that served,
	// how many calls it took, what it cost (the provider's figure, the
	// settings', a sheet's, or unpriced) and the candidates passed over.
	Served    domain.Served
	Attempts  int
	Cost      domain.Cost
	Fallbacks []Fallback
}
