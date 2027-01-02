package scripted

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"sync"
	"unicode"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// DefaultEmbedDim is the width of a scripted vector when nothing else is
// asked: small enough to read in a failing test, wide enough that the words
// of a fixture rarely share a slot.
const DefaultEmbedDim = 32

// embedModel is the model the scripted embedder says answered.
const embedModel = "scripted-embed"

// Vector is the scripted embedding of text, dim wide: a hashed bag of words
// (the lower-cased runs of letters and digits, each hashed to a slot and a
// sign), counted and scaled to unit length. It is a function of the text
// alone and the same on every machine, so a test may assert exact vectors;
// texts that share words are near (their cosine is the overlap of their
// words), texts that share none are far, which is all a search test needs of
// a model. The order of the words is not kept. A text with no word (only
// punctuation) is embedded as one token, itself, so no text has no vector.
func Vector(text string, dim int) []float32 {
	if dim <= 0 {
		dim = DefaultEmbedDim
	}
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) == 0 {
		words = []string{text}
	}
	v := make([]float64, dim)
	first := 0
	for i, w := range words {
		h := fnv.New64a()
		_, _ = h.Write([]byte(w))
		sum := h.Sum64()
		at := int(sum % uint64(dim))
		if i == 0 {
			first = at
		}
		if (sum>>40)&1 == 0 {
			v[at]++
		} else {
			v[at]--
		}
	}
	var norm float64
	for _, x := range v {
		norm += x * x
	}
	if norm == 0 { // words that cancelled each other out: still a vector
		v[first], norm = 1, 1
	}
	out := make([]float32, dim)
	scale := 1 / math.Sqrt(norm)
	for i, x := range v {
		out[i] = float32(x * scale)
	}
	return out
}

// Embedder is the scripted embedder: deterministic vectors from the text
// (Vector) and the faults a search test needs of a model, as the scripted
// Provider is for a chat model. It implements domain.Embedder itself, for the
// tests of a module, and the Provider embeds through one (SetEmbedder), so the
// same script runs under the real gateway. Safe for concurrent use.
type Embedder struct {
	mu       sync.Mutex
	dim      int
	maxChars int
	wrongDim int
	fixed    map[string][]float32
	fail     []error
	failWhen func(domain.EmbedRequest) error
	seen     []domain.EmbedRequest
}

// NewEmbedder returns an embedder of DefaultEmbedDim that fails nothing.
func NewEmbedder() *Embedder {
	return &Embedder{dim: DefaultEmbedDim, fixed: map[string][]float32{}}
}

// SetDim is the width of the vectors when a request asks for none.
func (e *Embedder) SetDim(n int) *Embedder {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dim = n
	return e
}

// SetMaxChars is the longest input the model takes, in characters; a longer
// one is refused as req.invalid, naming the limit. 0, the default, is no limit.
func (e *Embedder) SetMaxChars(n int) *Embedder {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.maxChars = n
	return e
}

// Fix chooses the vector for one exact text, in place of its hash.
func (e *Embedder) Fix(text string, vector []float32) *Embedder {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.fixed[text] = append([]float32(nil), vector...)
	return e
}

// WrongDim makes every vector n wide whatever the request asked for: a model
// that ignores the dimensions it was given. The embedder does not know it is
// wrong; whoever reads the result checks it (EmbedResult.Check, the
// gateway's own).
func (e *Embedder) WrongDim(n int) *Embedder {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.wrongDim = n
	return e
}

// FailNext fails the next n calls with err, as it is given (a domain error
// for a module's test, a *model.Error for a gateway's: a refusal, a rate
// limit, unavailable), and then serves again.
func (e *Embedder) FailNext(n int, err error) *Embedder {
	e.mu.Lock()
	defer e.mu.Unlock()
	for range n {
		e.fail = append(e.fail, err)
	}
	return e
}

// FailWhen fails a call whose request the function returns an error for
// (nil serves it): a model that refuses one text in a batch.
func (e *Embedder) FailWhen(f func(domain.EmbedRequest) error) *Embedder {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.failWhen = f
	return e
}

// Requests returns every request so far, in arrival order, the refused
// ones included: a call that failed was still made.
func (e *Embedder) Requests() []domain.EmbedRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]domain.EmbedRequest(nil), e.seen...)
}

// Embed implements domain.Embedder.
func (e *Embedder) Embed(ctx context.Context, req domain.EmbedRequest) (domain.EmbedResult, error) {
	res, refusal, err := e.run(ctx, req)
	switch {
	case refusal != nil:
		return domain.EmbedResult{}, refusal
	case err != nil && ctx.Err() != nil && err == ctx.Err():
		return domain.EmbedResult{}, domain.Unavailable("the embedding call was cancelled", err)
	case err != nil:
		return domain.EmbedResult{}, err
	}
	return res, nil
}

// run answers a request: the result, or a refusal of the request itself
// (what a model says of a request it will not serve), or a fault.
func (e *Embedder) run(ctx context.Context, req domain.EmbedRequest) (res domain.EmbedResult, refusal *domain.Error, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seen = append(e.seen, req)
	if err := ctx.Err(); err != nil {
		return res, nil, err
	}
	if len(e.fail) > 0 {
		err, e.fail = e.fail[0], e.fail[1:]
		return res, nil, err
	}
	if e.failWhen != nil {
		if err := e.failWhen(req); err != nil {
			return res, nil, err
		}
	}
	if err := req.Validate(); err != nil {
		return res, domain.As(err), nil
	}
	if e.maxChars > 0 {
		for i, in := range req.Inputs {
			if len(in) > e.maxChars {
				return res, domain.Invalid(fmt.Sprintf("input %d is %d characters, past the model's limit of %d", i, len(in), e.maxChars),
					domain.FieldDetail(fmt.Sprintf("inputs[%d]", i), "max_length", fmt.Sprintf("at most %d characters", e.maxChars))), nil
			}
		}
	}
	dim := e.dim
	if req.Dimensions > 0 {
		dim = req.Dimensions
	}
	if e.wrongDim > 0 {
		dim = e.wrongDim
	}
	var tokens int64
	for _, in := range req.Inputs {
		v, ok := e.fixed[in]
		if ok {
			v = append([]float32(nil), v...)
		} else {
			v = Vector(in, dim)
		}
		res.Vectors = append(res.Vectors, v)
		tokens += int64((len(in) + 3) / 4)
	}
	res.Model, res.Dim, res.Usage = embedModel, len(res.Vectors[0]), domain.Usage{Input: tokens}
	return res, nil, nil
}

// SetEmbedder replaces the embedder the provider embeds through; the default
// is a fresh NewEmbedder.
func (p *Provider) SetEmbedder(e *Embedder) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.embedder = e
}

// EmbedRequests returns a copy of every embedding request so far, in arrival
// order.
func (p *Provider) EmbedRequests() []model.EmbedRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]model.EmbedRequest(nil), p.embedSeen...)
}

var _ model.Embedder = (*Provider)(nil)

// Embed implements model.Embedder: the request goes through the provider's
// embedder, a fault comes back as it was given, and a refusal of the request
// is the provider's invalid, in its words.
func (p *Provider) Embed(ctx context.Context, req model.EmbedRequest) (*model.EmbedResponse, error) {
	p.mu.Lock()
	p.embedSeen = append(p.embedSeen, req)
	if p.embedder == nil {
		p.embedder = NewEmbedder()
	}
	e := p.embedder
	p.mu.Unlock()
	res, refusal, err := e.run(ctx, domain.EmbedRequest{Inputs: req.Inputs, Kind: req.Kind, Dimensions: req.Dimensions})
	switch {
	case refusal != nil:
		return nil, model.Invalid(p.name, refusal.Reason)
	case err != nil:
		return nil, err
	}
	answered := req.Model
	if answered == "" {
		answered = res.Model
	}
	return &model.EmbedResponse{Model: answered, Vectors: res.Vectors, Usage: res.Usage}, nil
}
