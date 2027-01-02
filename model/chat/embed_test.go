package chat_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/embedtest"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/breaker"
	"github.com/loaapp/arbor/model/chat"
	"github.com/loaapp/arbor/model/gateway"
	"github.com/loaapp/arbor/model/scripted"
)

// embedServer is a server of OpenAI's POST /embeddings shape: what OpenAI,
// Ollama's /v1, LiteLLM and a Cloudflare gateway answer. A vector is the
// scripted embedder's, so a test can tell which text it belongs to.
type embedServer struct {
	t   *testing.T
	srv *httptest.Server

	mu      sync.Mutex
	paths   []string
	headers []http.Header
	bodies  []map[string]json.RawMessage

	dim      int                                               // the width of a vector when the request names none (32)
	maxChars int                                               // an input longer than this is refused as past the model's window (0: none)
	reverse  bool                                              // answer in reverse order, each with its index
	respond  func(w http.ResponseWriter, r *http.Request) bool // takes over the answer when it returns true
	header   map[string]string                                 // extra response headers
}

func newEmbedServer(t *testing.T) *embedServer {
	t.Helper()
	s := &embedServer{t: t, dim: scripted.DefaultEmbedDim}
	s.srv = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *embedServer) handle(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]json.RawMessage
	_ = json.Unmarshal(raw, &body)
	s.mu.Lock()
	s.paths = append(s.paths, r.Method+" "+r.URL.Path)
	s.headers = append(s.headers, r.Header.Clone())
	s.bodies = append(s.bodies, body)
	respond, reverse, maxChars, dim, extra := s.respond, s.reverse, s.maxChars, s.dim, s.header
	s.mu.Unlock()
	if respond != nil && respond(w, r) {
		return
	}
	var inputs []string
	if err := json.Unmarshal(body["input"], &inputs); err != nil {
		var one string
		require.NoError(s.t, json.Unmarshal(body["input"], &one), "input is a string or a list of them")
		inputs = []string{one}
	}
	if _, ok := body["dimensions"]; ok {
		require.NoError(s.t, json.Unmarshal(body["dimensions"], &dim))
	}
	w.Header().Set("Content-Type", "application/json")
	for k, v := range extra {
		w.Header().Set(k, v)
	}
	tokens := 0
	type item struct {
		Object    string    `json:"object"`
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	}
	data := make([]item, len(inputs))
	for i, in := range inputs {
		if in == "" {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"input cannot be an empty string","type":"invalid_request_error"}}`)
			return
		}
		if maxChars > 0 && len(in) > maxChars {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"error":{"message":"input %d is %d characters, past the model's limit of %d","type":"invalid_request_error","code":"context_length_exceeded"}}`, i, len(in), maxChars)
			return
		}
		tokens += (len(in) + 3) / 4
		data[i] = item{Object: "embedding", Index: i, Embedding: scripted.Vector(in, dim)}
	}
	if reverse {
		for i, j := 0, len(data)-1; i < j; i, j = i+1, j-1 {
			data[i], data[j] = data[j], data[i]
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list", "model": "embed-model-2026", "data": data,
		"usage": map[string]int{"prompt_tokens": tokens, "total_tokens": tokens},
	})
}

func (s *embedServer) provider(ep ...func(*model.Endpoint)) model.Embedder {
	s.t.Helper()
	e := model.Endpoint{BaseURL: s.srv.URL + "/v1", HTTPClient: s.srv.Client()}
	for _, f := range ep {
		f(&e)
	}
	p, err := chat.New(e)
	require.NoError(s.t, err)
	return p // the chat provider has the embedding face
}

func (s *embedServer) body(i int) map[string]json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Greater(s.t, len(s.bodies), i)
	return s.bodies[i]
}

func TestChatEmbedsOverPostEmbeddings(t *testing.T) {
	s := newEmbedServer(t)
	p := s.provider(func(e *model.Endpoint) {
		e.APIKey = "sk-embed"
		e.Headers = map[string]string{"X-Gateway-Token": "gw"}
	})
	res, err := p.Embed(context.Background(), model.EmbedRequest{Model: "nomic-embed-text", Inputs: []string{"tall redwood", "a short fern"}, Kind: domain.EmbedQuery})
	require.NoError(t, err)

	assert.Equal(t, []string{"POST /v1/embeddings"}, s.paths)
	assert.Equal(t, "Bearer sk-embed", s.headers[0].Get("Authorization"))
	assert.Equal(t, "gw", s.headers[0].Get("X-Gateway-Token"))
	body := s.body(0)
	assert.JSONEq(t, `"nomic-embed-text"`, string(body["model"]))
	assert.JSONEq(t, `["tall redwood","a short fern"]`, string(body["input"]), "the whole batch in one request")
	assert.JSONEq(t, `"float"`, string(body["encoding_format"]), "vectors as numbers, whatever the SDK's default")
	assert.NotContains(t, body, "dimensions", "none asked, none sent: a server that does not know the field is not told")
	assert.NotContains(t, body, "kind", "the query/document kind is Arbor's, not OpenAI's")

	require.Len(t, res.Vectors, 2)
	assert.Equal(t, scripted.Vector("tall redwood", 32), res.Vectors[0])
	assert.Equal(t, scripted.Vector("a short fern", 32), res.Vectors[1])
	assert.Equal(t, "embed-model-2026", res.Model, "the model as the server reports it")
	assert.Equal(t, domain.Usage{Input: 6}, res.Usage, "the prompt tokens: an embedding has no output")
	assert.Nil(t, res.CostMicros)
}

func TestChatSendsDimensionsAndOptions(t *testing.T) {
	s := newEmbedServer(t)
	p := s.provider()
	res, err := p.Embed(context.Background(), model.EmbedRequest{
		Model: "text-embedding-3-small", Inputs: []string{"x"}, Dimensions: 8,
		Options: map[string]json.RawMessage{"user": json.RawMessage(`"arbor"`), "truncate": json.RawMessage(`false`)},
	})
	require.NoError(t, err)
	body := s.body(0)
	assert.JSONEq(t, `8`, string(body["dimensions"]))
	assert.JSONEq(t, `"arbor"`, string(body["user"]), "an option is laid over the body as it is")
	assert.JSONEq(t, `false`, string(body["truncate"]))
	assert.Len(t, res.Vectors[0], 8)
}

// A server may answer a batch in any order, each with its index: the
// response is in the order of the inputs.
func TestChatPutsVectorsInTheOrderOfTheInputs(t *testing.T) {
	s := newEmbedServer(t)
	s.reverse = true
	in := []string{"first text", "second text", "third one"}
	res, err := s.provider().Embed(context.Background(), model.EmbedRequest{Model: "m", Inputs: in})
	require.NoError(t, err)
	for i, text := range in {
		assert.Equal(t, scripted.Vector(text, 32), res.Vectors[i], "input %d", i)
	}
}

func TestAGatewayReportedCostComesBack(t *testing.T) {
	s := newEmbedServer(t)
	s.header = map[string]string{"x-litellm-response-cost": "0.000042"}
	res, err := s.provider().Embed(context.Background(), model.EmbedRequest{Model: "m", Inputs: []string{"x"}})
	require.NoError(t, err)
	require.NotNil(t, res.CostMicros)
	assert.Equal(t, int64(42), *res.CostMicros)
}

// What the server refuses is classified as a chat call's refusal is, since
// the gateway decides from the class alone.
func TestChatClassifiesEmbeddingFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		header map[string]string
		body   string
		class  model.Class
	}{
		"rate limited":                           {429, map[string]string{"Retry-After": "7"}, `{"error":{"message":"slow down","code":"rate_limit_exceeded"}}`, model.ClassRateLimited},
		"bad credentials":                        {401, nil, `{"error":{"message":"bad key"}}`, model.ClassAuth},
		"the server broke":                       {503, nil, `unavailable`, model.ClassTransient},
		"a spent budget":                         {402, nil, `{"error":{"code":"insufficient_quota","message":"out of credit"}}`, model.ClassBudget},
		"a text too long":                        {400, nil, `{"error":{"message":"too many tokens","code":"context_length_exceeded"}}`, model.ClassContextLength},
		"ollama's own words for a text too long": {400, nil, `{"error":{"message":"input after truncation exceeds maximum context length","type":"invalid_request_error","param":null,"code":null}}`, model.ClassContextLength},
		"ollama, the model not pulled":           {404, nil, `{"error":{"message":"model 'nomic-embed-text' not found","type":"not_found_error","param":null,"code":null}}`, model.ClassInvalid},
		"no such model":                          {404, nil, `{"error":{"message":"model \"nope\" not found"}}`, model.ClassInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			s := newEmbedServer(t)
			s.respond = func(w http.ResponseWriter, _ *http.Request) bool {
				for k, v := range tc.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
				return true
			}
			_, err := s.provider().Embed(context.Background(), model.EmbedRequest{Model: "m", Inputs: []string{"x"}})
			var me *model.Error
			require.ErrorAs(t, err, &me)
			assert.Equal(t, tc.class, me.Class)
			assert.Equal(t, "chat", me.Provider)
			if tc.class == model.ClassRateLimited {
				assert.Equal(t, 7*time.Second, me.RetryAfter)
			}
		})
	}
}

// A 2xx that is not what the API promises is malformed, not a result.
func TestChatRefusesAnEmbeddingReplyThatIsNotOne(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":                      `<html>`,
		"no data":                       `{"object":"list","model":"m","data":[],"usage":{"prompt_tokens":1,"total_tokens":1}}`,
		"fewer than the inputs":         `{"object":"list","model":"m","data":[{"index":0,"embedding":[1,0]}],"usage":{"prompt_tokens":1,"total_tokens":1}}`,
		"an index repeated":             `{"object":"list","model":"m","data":[{"index":0,"embedding":[1,0]},{"index":0,"embedding":[0,1]}],"usage":{"prompt_tokens":1,"total_tokens":1}}`,
		"an index out of range":         `{"object":"list","model":"m","data":[{"index":0,"embedding":[1,0]},{"index":5,"embedding":[0,1]}],"usage":{"prompt_tokens":1,"total_tokens":1}}`,
		"an embedding that is a string": `{"object":"list","model":"m","data":[{"index":0,"embedding":"AAAA"},{"index":1,"embedding":"AAAA"}],"usage":{"prompt_tokens":1,"total_tokens":1}}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newEmbedServer(t)
			s.respond = func(w http.ResponseWriter, _ *http.Request) bool {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, body)
				return true
			}
			_, err := s.provider().Embed(context.Background(), model.EmbedRequest{Model: "m", Inputs: []string{"a", "b"}})
			var me *model.Error
			require.ErrorAs(t, err, &me)
			assert.Equal(t, model.ClassMalformed, me.Class)
		})
	}
}

func TestChatEmbedsNothingOnABrokenEndpointOrACancelledContext(t *testing.T) {
	p, err := chat.New(model.Endpoint{BaseURL: "http://bad host/v1"})
	require.NoError(t, err)
	_, err = p.Embed(context.Background(), model.EmbedRequest{Model: "m", Inputs: []string{"x"}})
	var me *model.Error
	require.ErrorAs(t, err, &me)
	assert.Equal(t, model.ClassInvalid, me.Class, "an endpoint that cannot be called says so, as Generate does")

	s := newEmbedServer(t)
	done, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = s.provider().Embed(done, model.EmbedRequest{Model: "m", Inputs: []string{"x"}})
	assert.ErrorIs(t, err, context.Canceled, "the caller's cancellation is returned as it is")
	assert.Empty(t, s.paths, "and nothing was sent")
}

// ---- the contract, through the gateway ---------------------------------------

type clock struct{}

func (clock) Now() time.Time { return time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC) }

// timers fire at once: the contract is not about time.
type timers struct{}

func (timers) After(time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- time.Time{}
	return ch
}

type registry struct{ p model.Provider }

func (r registry) For(context.Context, domain.ModelConfig) (model.Provider, error) { return r.p, nil }

func gatewayEmbedder(t *testing.T, s *embedServer) domain.Embedder {
	t.Helper()
	p, err := chat.New(model.Endpoint{BaseURL: s.srv.URL + "/v1", HTTPClient: s.srv.Client()})
	require.NoError(t, err)
	gw := gateway.New(gateway.Config{Providers: registry{p}, Breaker: breaker.NewLocal(breaker.Config{Clock: clock{}}), Clock: clock{}, Timers: timers{}})
	policy := domain.ModelConfig{API: "chat", Model: "nomic-embed-text", BaseURL: s.srv.URL + "/v1"}.Policy()
	return gateway.NewEmbedder(gw, policy, domain.SecretContext{})
}

// The chat provider, through the gateway, against a server of OpenAI's shape,
// holds the contract of domain.Embedder.
func TestTheChatEmbedderHoldsTheContract(t *testing.T) {
	embedtest.Run(t, func(t *testing.T) embedtest.Harness {
		s := newEmbedServer(t)
		s.maxChars = 256
		return embedtest.Harness{
			Embedder: gatewayEmbedder(t, s), Dim: scripted.DefaultEmbedDim, Deterministic: true,
			Dimensions: 16, Long: strings.Repeat("word ", 60), LongLimit: "256",
		}
	})
}
