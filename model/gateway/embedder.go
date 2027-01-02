package gateway

import (
	"context"
	"errors"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// Embedder is the gateway's domain.Embedder (docs/2026-12-26-design-embeddings.md
// §12.1): a policy's candidates and the credentials of whoever pays, with
// Gateway.Embed underneath. It is the default embedder of search; an embedder
// of Arbor who brings their own replaces it with arbor.WithEmbedder. It is
// cheap to make and holds no state of its own, so the caller that knows the
// app's embedding policy makes one for each call or keeps one.
type Embedder struct {
	g      *Gateway
	policy domain.ModelPolicy
	cred   domain.SecretContext
}

var _ domain.Embedder = (*Embedder)(nil)

// NewEmbedder makes the embedder of policy (its candidates name the
// embedding models, in the order they are tried), the providers' references
// resolved for cred (the app and partition the call is made for).
func NewEmbedder(g *Gateway, policy domain.ModelPolicy, cred domain.SecretContext) *Embedder {
	return &Embedder{g: g, policy: policy, cred: cred}
}

// Embed implements domain.Embedder. A request that is not valid is refused
// before any model is asked; what the gateway fails with is put in the
// domain's codes: a request a model refuses (an input past its window, its
// content, the shape) is req.invalid, in the model's words; a budget spent is
// limit.budget and a rate limit that named its wait limit.rate; a done
// context, and everything else (no candidate reachable, credentials refused,
// an unreadable reply), is unavailable, which a caller that can do without
// (search falls back to lexical) treats alike.
func (e *Embedder) Embed(ctx context.Context, req domain.EmbedRequest) (domain.EmbedResult, error) {
	if err := req.Validate(); err != nil {
		return domain.EmbedResult{}, err
	}
	res, err := e.g.Embed(ctx, e.policy, model.EmbedRequest{Inputs: req.Inputs, Kind: req.Kind, Dimensions: req.Dimensions, Credentials: e.cred})
	if err != nil {
		return domain.EmbedResult{}, domainError(err)
	}
	served := res.Served.Model
	if served == "" {
		served = res.Model
	}
	return domain.EmbedResult{Vectors: res.Vectors, Model: served, Dim: len(res.Vectors[0]), Usage: res.Usage, Cost: res.Cost}, nil
}

// domainError is a gateway embedding failure in the domain's codes.
func domainError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return domain.Unavailable("the embedding call did not finish: its context ended", err)
	}
	if l, ok := domain.ModelLimitOf(err); ok {
		words := l.Message
		if words == "" {
			words = "the embedding model's limit is reached"
		}
		if l.Budget() {
			return domain.LimitBudget(words).WithCause(err)
		}
		return domain.LimitRate(words).WithCause(err)
	}
	switch model.ClassOf(err) {
	case model.ClassInvalid, model.ClassContextLength, model.ClassContentFilter:
		words := model.SentenceOf(err)
		if words == "" {
			words = "the embedding model refused the request"
		}
		return domain.Invalid(words).WithCause(err)
	}
	return domain.Unavailable("the embedding model could not serve the call", err)
}
