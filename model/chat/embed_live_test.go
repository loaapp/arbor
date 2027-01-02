package chat_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"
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
	"github.com/loaapp/arbor/tooltest"
)

// The dev embedding model of docs/2026-12-26-design-embeddings.md §10 (the
// owner's ruling D11): nomic-embed-text, 768 dimensions, through Ollama's
// /v1/embeddings. It is the stage's way of exercising a real model for free.
const (
	ollamaEmbedModel = "nomic-embed-text"
	ollamaEmbedDim   = 768
)

// ollamaBase is the server's address: OLLAMA_HOST as Ollama itself reads it
// (a host:port or a URL), else the default.
func ollamaBase() string {
	host := strings.TrimSpace(os.Getenv("OLLAMA_HOST"))
	switch {
	case host == "":
		return "http://localhost:11434"
	case strings.Contains(host, "://"):
		return strings.TrimRight(host, "/")
	}
	return "http://" + host
}

// needOllamaEmbeddings is tooltest's decision for the live test, as for
// every test that needs a tool: the probe says what is missing (the
// executable, a server that answers, the model pulled), tooltest says run,
// skip or fail by ARBOR_REQUIRE_TOOLS, and this code never skips on its own.
func needOllamaEmbeddings(t *testing.T) string {
	t.Helper()
	base := ollamaBase()
	tooltest.Need(t, tooltest.Ollama, func() tooltest.Probe {
		p := tooltest.OnPath(tooltest.Ollama)
		if !p.Present {
			return p
		}
		absent := func(format string, args ...any) tooltest.Probe {
			return tooltest.Probe{Path: p.Path, Answer: fmt.Sprintf(format, args...)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/tags", nil)
		if err != nil {
			return absent("the server address %q is not usable: %v", base, err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return absent("no Ollama server answers at %s: %v (start it with ollama serve)", base, err)
		}
		defer resp.Body.Close()
		var tags struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
			return absent("the server at %s did not list its models: %v", base, err)
		}
		for _, m := range tags.Models {
			if m.Name == ollamaEmbedModel || strings.HasPrefix(m.Name, ollamaEmbedModel+":") {
				return p
			}
		}
		return absent("%s is not pulled on the server at %s (ollama pull %s)", ollamaEmbedModel, base, ollamaEmbedModel)
	})
	return base
}

// A real model behind the real provider and the real gateway holds the
// contract of domain.Embedder, and what it embeds is near what it means.
func TestOllamaEmbedsWithNomic(t *testing.T) {
	base := needOllamaEmbeddings(t)
	p, err := chat.New(model.Endpoint{BaseURL: base + "/v1"})
	require.NoError(t, err)
	gw := gateway.New(gateway.Config{Providers: registry{p}, Breaker: breaker.NewLocal(breaker.Config{Clock: clock{}}), Clock: clock{}, Timers: timers{}})
	price := 0.0
	policy := domain.ModelConfig{API: "chat", Model: ollamaEmbedModel, BaseURL: base + "/v1", Price: &domain.ModelPrice{Input: &price, Output: &price}}.Policy()
	e := gateway.NewEmbedder(gw, policy, domain.SecretContext{})

	embedtest.Run(t, func(t *testing.T) embedtest.Harness {
		return embedtest.Harness{Embedder: e, Dim: ollamaEmbedDim}
	})

	res, err := e.Embed(context.Background(), domain.EmbedRequest{Inputs: []string{
		"search_query: which trees grow tallest",
		"search_document: Coast redwoods are the tallest trees on Earth, some over 110 metres.",
		"search_document: The quarterly invoice reconciliation is due on the fifth.",
	}})
	require.NoError(t, err)
	assert.Equal(t, domain.CostFromSettings, res.Cost.Source, "a local model is priced at zero as a statement")
	assert.True(t, res.Cost.Priced)
	assert.Zero(t, res.Cost.Total)
	assert.Positive(t, res.Usage.Input)
	near, far := dot(res.Vectors[0], res.Vectors[1]), dot(res.Vectors[0], res.Vectors[2])
	assert.Greater(t, near, far, "the answer about trees is nearer the question than the invoice is")
}

// dot is a cosine for unit vectors and a monotone stand-in for any.
func dot(a, b []float32) float64 {
	var d, na, nb float64
	for i := range a {
		d += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	return d / (math.Sqrt(na) * math.Sqrt(nb))
}
