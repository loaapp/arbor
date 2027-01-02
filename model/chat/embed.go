package chat

import (
	"context"
	"io"
	"net/http"
	"strconv"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

var _ model.Embedder = (*Provider)(nil)

// Embed implements model.Embedder over POST {base_url}/embeddings, OpenAI's
// shape, which OpenAI, Ollama (/v1/embeddings), LiteLLM and a Cloudflare AI
// Gateway serve (docs/2026-12-26-design-embeddings.md §1.3, §10). The whole
// batch goes in one request as a list of strings; vectors are asked for as
// numbers (the encoding_format field) whatever the SDK's default, and
// dimensions only when the request names them. The request's Kind has no
// field on this wire and is not sent. The reply is checked for the shape the
// API promises before it is trusted: a vector for each input, each at its
// own index however the server ordered them, each a list of numbers.
func (p *Provider) Embed(ctx context.Context, req model.EmbedRequest) (*model.EmbedResponse, error) {
	if p.unusable != nil {
		return nil, p.unusable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(req.Inputs) == 0 {
		return nil, model.Invalid(name, "there is nothing to embed")
	}
	body := openai.EmbeddingNewParams{
		Model:          req.Model,
		Input:          openai.EmbeddingNewParamsInputUnion{OfArrayOfStrings: req.Inputs},
		EncodingFormat: openai.EmbeddingNewParamsEncodingFormatFloat,
	}
	if req.Dimensions > 0 {
		body.Dimensions = param.NewOpt(int64(req.Dimensions))
	}
	if len(req.Options) > 0 {
		extra := make(map[string]any, len(req.Options))
		for k, v := range req.Options {
			extra[k] = v
		}
		body.SetExtraFields(extra)
	}

	resp, err := p.postEmbeddings(ctx, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, unreadable(ctx, "the reply is not an embedding list", err)
	}
	var out openai.CreateEmbeddingResponse
	if err := decode(raw, &out); err != nil {
		return nil, unreadable(ctx, "the reply is not an embedding list", err)
	}
	if len(out.Data) != len(req.Inputs) {
		return nil, model.Malformed(name, "the reply has "+strconv.Itoa(len(out.Data))+" embeddings for "+strconv.Itoa(len(req.Inputs))+" inputs", nil)
	}
	// each vector at its own index; a server that names none answers in order
	vectors := make([][]float32, len(req.Inputs))
	for pos, d := range out.Data {
		at := pos
		if d.JSON.Index.Valid() {
			at = int(d.Index)
		}
		if at < 0 || at >= len(vectors) || vectors[at] != nil {
			return nil, model.Malformed(name, "the reply's embeddings do not have one index each", nil)
		}
		if len(d.Embedding) == 0 {
			return nil, model.Malformed(name, "an embedding in the reply is not a list of numbers", nil)
		}
		v := make([]float32, len(d.Embedding))
		for i, x := range d.Embedding {
			v[i] = float32(x)
		}
		vectors[at] = v
	}
	tokens := out.Usage.PromptTokens
	if tokens == 0 {
		tokens = out.Usage.TotalTokens
	}
	answered := out.Model
	if answered == "" {
		answered = req.Model
	}
	return &model.EmbedResponse{Model: answered, Vectors: vectors, Usage: domain.Usage{Input: tokens}, CostMicros: model.CostFromHeaders(resp.Header)}, nil
}

// postEmbeddings sends the request as post sends a chat one, and returns the
// 2xx reply with its body unread.
func (p *Provider) postEmbeddings(ctx context.Context, body openai.EmbeddingNewParams) (*http.Response, error) {
	var (
		resp *http.Response
		sent bool
	)
	_, err := p.embed.New(ctx, body,
		option.WithResponseBodyInto(&resp),
		option.WithMiddleware(func(r *http.Request, next option.MiddlewareNext) (*http.Response, error) {
			otel.GetTextMapPropagator().Inject(r.Context(), propagation.HeaderCarrier(r.Header))
			sent = true
			return next(r)
		}))
	return reply2xx(ctx, err, resp, sent)
}
