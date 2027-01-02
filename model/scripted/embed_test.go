package scripted_test

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/embedtest"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
)

func cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// The scripted embedder holds the contract of domain.Embedder as any
// embedder does.
func TestTheScriptedEmbedderHoldsTheContract(t *testing.T) {
	embedtest.Run(t, func(t *testing.T) embedtest.Harness {
		return embedtest.Harness{
			Embedder: scripted.NewEmbedder().SetMaxChars(200), Dim: scripted.DefaultEmbedDim, Deterministic: true,
			Dimensions: 16, Long: strings.Repeat("word ", 60), LongLimit: "200",
		}
	})
}

// A vector is a function of the text alone, the same on every machine: a
// hashed bag of words, so texts that share words are near and texts that
// share none are far, which is all a search test needs of a model.
func TestAVectorIsTheHashedBagOfItsWords(t *testing.T) {
	v := scripted.Vector("the redwood grows tall", scripted.DefaultEmbedDim)
	assert.Equal(t, v, scripted.Vector("the redwood grows tall", scripted.DefaultEmbedDim), "deterministic")
	assert.Len(t, v, scripted.DefaultEmbedDim)
	var norm float64
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	assert.InDelta(t, 1, norm, 1e-5, "unit length, so a dot product is a cosine")

	assert.Equal(t, scripted.Vector("Redwood!", 32), scripted.Vector("redwood", 32), "case and punctuation are not words")
	assert.Equal(t, scripted.Vector("a b", 32), scripted.Vector("b   a", 32), "order is not kept: a bag")

	near := cosine(v, scripted.Vector("a tall redwood", 32))
	far := cosine(v, scripted.Vector("quarterly invoice reconciliation", 32))
	assert.Greater(t, near, 0.5, "shared words are near")
	assert.Less(t, far, 0.3, "no shared word is far")
	assert.Greater(t, near, far)

	assert.Len(t, scripted.Vector("x", 7), 7, "any dimension asked for")
	assert.NotEmpty(t, scripted.Vector("!!! ???", 32), "a text of no words still has a vector")
	assert.NotEqual(t, scripted.Vector("!!!", 32), scripted.Vector("???", 32), "and its own")
}

func TestAChosenVectorWinsOverTheHash(t *testing.T) {
	e := scripted.NewEmbedder().SetDim(3).Fix("deep clay", []float32{0, 1, 0})
	res, err := e.Embed(context.Background(), domain.EmbedRequest{Inputs: []string{"deep clay", "other"}})
	require.NoError(t, err)
	assert.Equal(t, []float32{0, 1, 0}, res.Vectors[0])
	assert.Len(t, res.Vectors[1], 3)
}

func TestTheScriptedEmbedderReportsUsageAndKeepsWhatItWasAsked(t *testing.T) {
	e := scripted.NewEmbedder()
	res, err := e.Embed(context.Background(), domain.EmbedRequest{Inputs: []string{"12345678", "1234"}, Kind: domain.EmbedQuery})
	require.NoError(t, err)
	assert.Equal(t, int64(3), res.Usage.Input, "a token to four characters, as the scripted model counts")
	assert.Equal(t, "scripted-embed", res.Model)
	assert.Equal(t, scripted.DefaultEmbedDim, res.Dim)
	require.Len(t, e.Requests(), 1)
	assert.Equal(t, domain.EmbedQuery, e.Requests()[0].Kind)
}

func TestTheScriptedEmbedderFails(t *testing.T) {
	ctx := context.Background()
	req := domain.EmbedRequest{Inputs: []string{"anything"}}

	t.Run("the next calls, then recovers", func(t *testing.T) {
		e := scripted.NewEmbedder().FailNext(2, domain.Unavailable("the model is down", nil))
		for range 2 {
			_, err := e.Embed(ctx, req)
			require.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
		}
		_, err := e.Embed(ctx, req)
		require.NoError(t, err)
		assert.Len(t, e.Requests(), 3, "a refused call is still a call that was made")
	})

	t.Run("a refusal of the content", func(t *testing.T) {
		e := scripted.NewEmbedder().FailWhen(func(r domain.EmbedRequest) error {
			for _, in := range r.Inputs {
				if strings.Contains(in, "forbidden") {
					return domain.Invalid("the model refuses this text")
				}
			}
			return nil
		})
		_, err := e.Embed(ctx, domain.EmbedRequest{Inputs: []string{"fine", "a forbidden text"}})
		require.True(t, domain.HasCode(err, domain.CodeInvalidParams))
		_, err = e.Embed(ctx, domain.EmbedRequest{Inputs: []string{"fine"}})
		require.NoError(t, err)
	})

	t.Run("a wrong dimension", func(t *testing.T) {
		e := scripted.NewEmbedder().WrongDim(5)
		res, err := e.Embed(ctx, domain.EmbedRequest{Inputs: []string{"a", "b"}, Dimensions: 16})
		require.NoError(t, err, "the embedder does not know it is wrong: the one who reads the result checks it")
		assert.Len(t, res.Vectors[0], 5)
		require.Error(t, res.Check(domain.EmbedRequest{Inputs: []string{"a", "b"}, Dimensions: 16}))
	})

	t.Run("a done context", func(t *testing.T) {
		done, cancel := context.WithCancel(ctx)
		cancel()
		_, err := scripted.NewEmbedder().Embed(done, req)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	})
}

// The provider's face is the same embedder seen as a model.Embedder, so a
// scripted provider registered in the gateway embeds as a chat one does.
func TestTheScriptedProviderEmbedsThroughTheProviderFace(t *testing.T) {
	p := scripted.New("chat", nil)
	var _ model.Embedder = p
	res, err := p.Embed(context.Background(), model.EmbedRequest{Model: "nomic", Inputs: []string{"tall redwood", "short fern"}, Kind: domain.EmbedDocument})
	require.NoError(t, err)
	require.Len(t, res.Vectors, 2)
	assert.Equal(t, "nomic", res.Model, "the model it was asked for answers")
	assert.Equal(t, scripted.Vector("tall redwood", scripted.DefaultEmbedDim), res.Vectors[0])
	assert.Positive(t, res.Usage.Input)
	require.Len(t, p.EmbedRequests(), 1)
	assert.Equal(t, "nomic", p.EmbedRequests()[0].Model)

	_, err = p.Embed(context.Background(), model.EmbedRequest{Model: "nomic", Inputs: []string{""}})
	var me *model.Error
	require.ErrorAs(t, err, &me)
	assert.Equal(t, model.ClassInvalid, me.Class, "an empty text is the request's fault, in the provider's words")

	p.SetEmbedder(scripted.NewEmbedder().FailNext(1, &model.Error{Provider: "chat", Class: model.ClassTransient, Status: 503, Message: "down"}))
	_, err = p.Embed(context.Background(), model.EmbedRequest{Model: "nomic", Inputs: []string{"x"}})
	require.ErrorAs(t, err, &me)
	assert.Equal(t, model.ClassTransient, me.Class, "a fault is returned as it was given")
}
