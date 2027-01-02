package gateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/embedtest"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/breaker"
	"github.com/loaapp/arbor/model/gateway"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/model/scripted"
)

// ---- a provider that embeds ---------------------------------------------------

// estep is what an embedding provider does on one call.
type estep struct {
	vectors [][]float32 // nil: a vector of four for each input, from its text
	model   string
	usage   *domain.Usage // nil: 100 input tokens
	cost    *int64
	err     error
	block   bool // hold the call until its context ends
}

type eprovider struct {
	name string
	mu   sync.Mutex
	plan []estep
	seen []model.EmbedRequest
	in   chan struct{} // a blocking call arrived
	// genErr, when set, is what Generate fails with: the same endpoint
	// serves chat calls, and its budget is one.
	genErr error
}

func newEProvider(name string, plan ...estep) *eprovider {
	return &eprovider{name: name, plan: plan, in: make(chan struct{}, 64)}
}

func (p *eprovider) Name() string                     { return p.name }
func (p *eprovider) Capabilities() model.Capabilities { return model.Capabilities{} }
func (p *eprovider) Generate(context.Context, model.Request) iter.Seq2[model.Event, error] {
	return func(yield func(model.Event, error) bool) {
		if p.genErr != nil {
			yield(model.Event{}, p.genErr)
			return
		}
		yield(model.Event{Type: model.EventDone, Response: &model.Response{Output: []domain.Item{domain.AssistantText("ok")}, Finish: model.FinishStop}}, nil)
	}
}

func (p *eprovider) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.seen)
}

func (p *eprovider) request(i int) model.EmbedRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seen[i]
}

func (p *eprovider) Embed(ctx context.Context, req model.EmbedRequest) (*model.EmbedResponse, error) {
	p.mu.Lock()
	p.seen = append(p.seen, req)
	var s estep
	if len(p.plan) > 0 {
		s, p.plan = p.plan[0], p.plan[1:]
	}
	p.mu.Unlock()
	if s.block {
		p.in <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if s.err != nil {
		return nil, s.err
	}
	vs := s.vectors
	if vs == nil {
		for _, in := range req.Inputs {
			vs = append(vs, scripted.Vector(in, 4))
		}
	}
	usage := domain.Usage{Input: 100}
	if s.usage != nil {
		usage = *s.usage
	}
	served := s.model
	if served == "" {
		served = req.Model
	}
	return &model.EmbedResponse{Model: served, Vectors: vs, Usage: usage, CostMicros: s.cost}, nil
}

type eproviders map[string]model.Provider // by model name

func (ps eproviders) For(_ context.Context, c domain.ModelConfig) (model.Provider, error) {
	p, ok := ps[c.Model]
	if !ok {
		return nil, errors.New("no provider for " + c.Model)
	}
	return p, nil
}

type eharness struct {
	t       *testing.T
	timers  *timers
	breaker *breaker.Local
	gw      *gateway.Gateway
	a, b, c *eprovider
}

func newEHarness(t *testing.T, cfg ...func(*gateway.Config)) *eharness {
	t.Helper()
	h := &eharness{t: t, timers: newTimers(), a: newEProvider("anthropic"), b: newEProvider("responses"), c: newEProvider("chat")}
	h.breaker = breaker.NewLocal(breaker.Config{Clock: h.timers})
	s, err := price.ParseSheet([]byte(sheet))
	require.NoError(t, err)
	c := gateway.Config{
		Providers: eproviders{"alpha": h.a, "beta": h.b, "gamma": h.c},
		Breaker:   h.breaker, Pricer: s, Clock: h.timers, Timers: h.timers,
		Jitter: func() float64 { return 1 },
	}
	for _, f := range cfg {
		f(&c)
	}
	h.gw = gateway.New(c)
	return h
}

func embedAsk(inputs ...string) model.EmbedRequest {
	if len(inputs) == 0 {
		inputs = []string{"tall redwood", "short fern"}
	}
	return model.EmbedRequest{Inputs: inputs, Kind: domain.EmbedDocument}
}

func (h *eharness) ok(p domain.ModelPolicy, req model.EmbedRequest) *model.EmbedResponse {
	h.t.Helper()
	res, err := h.gw.Embed(context.Background(), p, req)
	require.NoError(h.t, err)
	require.NotNil(h.t, res)
	return res
}

func f64(v float64) *float64 { return &v }

// ---- the primary serves --------------------------------------------------------

func TestTheGatewayEmbedsThroughThePrimary(t *testing.T) {
	h := newEHarness(t)
	h.a.plan = []estep{{model: "alpha-2026", usage: &domain.Usage{Input: 1000}}}
	p := policy()
	p.Candidates[0].Provider = "fleet"
	res := h.ok(p, embedAsk())

	require.Len(t, res.Vectors, 2)
	assert.Equal(t, scripted.Vector("tall redwood", 4), res.Vectors[0])
	assert.Equal(t, domain.Served{Provider: "anthropic", Record: "fleet", Model: "alpha-2026", Rank: 0}, res.Served, "what ran is recorded, the model as the provider reports it")
	assert.Equal(t, 1, res.Attempts)
	assert.Empty(t, res.Fallbacks)
	assert.Equal(t, domain.Usage{Input: 1000}, res.Usage)
	assert.Equal(t, domain.Cost{Priced: true, Source: domain.CostFromSheet, SheetVersion: "test-1", Input: 2000, Total: 2000}, res.Cost,
		"an embedding is priced at the sheet's input rate, with no new price field: 1000 tokens at $2 a million")

	got := h.a.request(0)
	assert.Equal(t, "alpha", got.Model, "the candidate's model is asked for, not the request's")
	assert.Equal(t, []string{"tall redwood", "short fern"}, got.Inputs)
	assert.Equal(t, domain.EmbedDocument, got.Kind)
}

// A candidate's own generation options are not an embedding's: only its
// API's options go out, beside the dimensions asked for.
func TestTheCandidatesOptionsAndTheRequestsDimensionsReachTheProvider(t *testing.T) {
	h := newEHarness(t)
	p := policy(func(c *domain.ModelConfig) {
		c.Options = map[string]map[string]json.RawMessage{"anthropic": {"truncate": json.RawMessage(`false`)}, "responses": {"other": json.RawMessage(`1`)}}
	})
	req := embedAsk()
	req.Dimensions = 4
	h.ok(p, req)
	got := h.a.request(0)
	assert.Equal(t, 4, got.Dimensions)
	assert.JSONEq(t, `false`, string(got.Options["truncate"]))
	assert.NotContains(t, got.Options, "other", "another API's option never reaches this one")
}

// ---- pricing ----------------------------------------------------------------------

func TestAnEmbeddingCallIsPricedLikeAnyCall(t *testing.T) {
	t.Run("by a price the settings state, a local model's zero a statement", func(t *testing.T) {
		h := newEHarness(t)
		p := policy(func(c *domain.ModelConfig) { c.Price = &domain.ModelPrice{Input: f64(0), Output: f64(0)} })
		res := h.ok(p, embedAsk())
		assert.Equal(t, domain.Cost{Priced: true, Source: domain.CostFromSettings}, res.Cost, "zero, and said to be")
		p.Candidates[0].Price = &domain.ModelPrice{Input: f64(0.02), Output: f64(0)}
		h.a.plan = []estep{{usage: &domain.Usage{Input: 5000}}}
		res = h.ok(p, embedAsk())
		assert.Equal(t, int64(100), res.Cost.Total, "5000 tokens at two cents a million")
		assert.Equal(t, domain.CostFromSettings, res.Cost.Source)
	})
	t.Run("by the figure the provider or its gateway reported", func(t *testing.T) {
		h := newEHarness(t)
		m := int64(37)
		h.a.plan = []estep{{cost: &m}}
		res := h.ok(policy(), embedAsk())
		assert.Equal(t, domain.Cost{Priced: true, Total: 37, Source: domain.CostFromProvider}, res.Cost, "a reported cost wins over the sheet")
	})
	t.Run("a model no sheet lists is unpriced, never zero", func(t *testing.T) {
		h := newEHarness(t, func(c *gateway.Config) { c.Providers = eproviders{"nomic-embed-text": h0(t)} })
		res := h.ok(domain.ModelConfig{Model: "nomic-embed-text", API: "chat"}.Policy(), embedAsk())
		assert.False(t, res.Cost.Priced)
		assert.Equal(t, domain.CostUnpriced, res.Cost.Source)
		assert.Zero(t, res.Cost.Total)
		assert.Equal(t, int64(100), res.Usage.Input, "its tokens are still counted")
	})
	t.Run("by the model the provider says answered, else the one asked for", func(t *testing.T) {
		h := newEHarness(t)
		h.a.plan = []estep{{model: "beta", usage: &domain.Usage{Input: 1_000_000}}}
		res := h.ok(policy(), embedAsk())
		assert.Equal(t, int64(1_000_000), res.Cost.Total, "beta's sheet row, $1 a million: what answered is what is priced")
	})
}

func h0(t *testing.T) *eprovider { t.Helper(); return newEProvider("chat") }

// ---- fallback ------------------------------------------------------------------------

func TestAFailingPrimaryFallsBackToTheNextCandidate(t *testing.T) {
	h := newEHarness(t)
	h.a.plan = []estep{{err: transient()}, {err: transient()}, {err: transient()}}
	res := h.ok(policy(), embedAsk())
	assert.Equal(t, 1, res.Served.Rank)
	assert.Equal(t, 3, h.a.calls(), "retried twice before it was given up on")
	assert.Equal(t, []time.Duration{200 * time.Millisecond, 400 * time.Millisecond}, h.timers.short(), "the policy's backoff, doubled")
	require.Len(t, res.Fallbacks, 1)
	assert.Equal(t, gateway.ReasonFailed, res.Fallbacks[0].Reason)
	assert.Equal(t, model.ClassTransient, res.Fallbacks[0].Class)
	assert.Equal(t, 1, res.Attempts, "beta served at once")
}

func TestARequestTheCandidateRefusesIsNotRetriedAndNothingIsCountedAgainstIt(t *testing.T) {
	h := newEHarness(t)
	h.a.plan = []estep{{err: classed(model.ClassContextLength, 400)}}
	p := policy()
	res := h.ok(p, embedAsk())
	assert.Equal(t, 1, res.Served.Rank)
	assert.Equal(t, 1, h.a.calls(), "a window that is too small is not cured by asking again")
	assert.Empty(t, h.timers.short())
	assert.Equal(t, model.ClassContextLength, res.Fallbacks[0].Class)
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)))
}

// An API that has no embeddings (Anthropic's, as of this writing) is a
// candidate that cannot serve, found before anything is asked of it.
func TestACandidateWhoseAPIHasNoEmbeddingsIsPassedOver(t *testing.T) {
	h := newEHarness(t, func(c *gateway.Config) {
		c.Providers = eproviders{"alpha": newProvider("anthropic"), "beta": h0(t), "gamma": h0(t)}
	})
	res := h.ok(policy(), embedAsk())
	assert.Equal(t, 1, res.Served.Rank)
	require.Len(t, res.Fallbacks, 1)
	assert.Equal(t, gateway.ReasonFailed, res.Fallbacks[0].Reason)
	assert.Equal(t, model.ClassInvalid, res.Fallbacks[0].Class)
	assert.Contains(t, res.Fallbacks[0].Detail, "embed", "it says what it cannot do")
}

func TestAnAPIWithNoEmbeddingsAloneIsRefused(t *testing.T) {
	h := newEHarness(t, func(c *gateway.Config) { c.Providers = eproviders{"alpha": newProvider("anthropic")} })
	_, err := h.gw.Embed(context.Background(), domain.ModelConfig{Model: "alpha", API: "anthropic"}.Policy(), embedAsk())
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
}

func TestEveryCandidateFailingIsExhaustion(t *testing.T) {
	h := newEHarness(t)
	for _, p := range []*eprovider{h.a, h.b} {
		p.plan = []estep{{err: transient()}, {err: transient()}, {err: transient()}}
	}
	h.c.plan = []estep{{err: classed(model.ClassAuth, 403)}}
	_, err := h.gw.Embed(context.Background(), policy(), embedAsk())
	require.Error(t, err)
	var ex *gateway.Exhausted
	require.ErrorAs(t, err, &ex)
	require.Len(t, ex.Fallbacks, 3)
	assert.Equal(t, model.ClassAuth, model.ClassOf(err), "the class of the last failure")
}

func TestAPolicyThatNamesNoModelIsRefused(t *testing.T) {
	h := newEHarness(t)
	_, err := h.gw.Embed(context.Background(), domain.ModelPolicy{}, embedAsk())
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
}

// What a provider returns is checked before it is trusted: a count, a
// dimension or a value that is wrong is a malformed reply, retried and then
// passed over, never handed to an index.
func TestAnAnswerThatDoesNotFitTheRequestIsMalformed(t *testing.T) {
	for name, vs := range map[string][][]float32{
		"one vector for two inputs": {{1, 0, 0, 0}},
		"two widths":                {{1, 0, 0, 0}, {1, 0}},
		"not the width asked for":   {{1, 0}, {0, 1}},
		"a NaN":                     {{1, 0, 0, 0}, {float32(math.NaN()), 0, 0, 0}},
		"an empty vector":           {{}, {}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newEHarness(t)
			h.a.plan = []estep{{vectors: vs}, {vectors: vs}, {vectors: vs}}
			req := embedAsk()
			req.Dimensions = 4
			res := h.ok(policy(), req)
			assert.Equal(t, 1, res.Served.Rank, "beta's good vectors served")
			assert.Equal(t, 3, h.a.calls(), "a malformed reply is tried again, as a chat one is")
			assert.Equal(t, model.ClassMalformed, res.Fallbacks[0].Class)
		})
	}
}

func TestAnEmptyOrCancelledCallAsksNoOne(t *testing.T) {
	h := newEHarness(t)
	_, err := h.gw.Embed(context.Background(), policy(), model.EmbedRequest{})
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err), "nothing to embed is the request's fault")

	done, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = h.gw.Embed(done, policy(), embedAsk())
	assert.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, h.a.calls()+h.b.calls()+h.c.calls())
}

// ---- the breaker -----------------------------------------------------------------------

func TestAnOpenBreakerSkipsTheCandidateForAnEmbedding(t *testing.T) {
	h := newEHarness(t)
	p := policy()
	for range 5 {
		done, _, ok := h.breaker.Allow(keyOf(p, 0))
		require.True(t, ok)
		done(breaker.Failure)
	}
	res := h.ok(p, embedAsk())
	assert.Zero(t, h.a.calls(), "an open endpoint is not asked")
	assert.Equal(t, 1, res.Served.Rank)
	require.Len(t, res.Fallbacks, 1)
	assert.Equal(t, "open", res.Fallbacks[0].Reason)
}

// Embedding failures count against the same circuit as chat failures: the
// endpoint is one endpoint.
func TestEmbeddingFailuresOpenTheCircuit(t *testing.T) {
	h := newEHarness(t)
	p := policy()
	for range 5 {
		h.a.plan = []estep{{err: transient()}, {err: transient()}, {err: transient()}}
		h.ok(p, embedAsk())
	}
	assert.Equal(t, breaker.Open, h.breaker.State(keyOf(p, 0)))
	before := h.a.calls()
	h.ok(p, embedAsk())
	assert.Equal(t, before, h.a.calls())
}

func TestAnEmbeddingRateLimitThatNamesItsWaitThrottlesTheEndpoint(t *testing.T) {
	h := newEHarness(t)
	h.a.plan = []estep{{err: limited(20 * time.Second)}}
	p := policy()
	res := h.ok(p, embedAsk())
	assert.Equal(t, 1, res.Served.Rank)
	assert.Equal(t, breaker.Throttled, h.breaker.State(keyOf(p, 0)))
	assert.Empty(t, h.timers.short(), "no backoff: the endpoint said when")

	res = h.ok(p, embedAsk())
	assert.Equal(t, 1, h.a.calls(), "skipped without being asked")
	assert.Equal(t, "throttled", res.Fallbacks[0].Reason)

	h.timers.advance(20*time.Second + time.Nanosecond)
	assert.Equal(t, 0, h.ok(p, embedAsk()).Served.Rank, "and used again once the time is up")
}

func TestARateLimitThatNamesNoWaitIsBackedOffFrom(t *testing.T) {
	h := newEHarness(t)
	h.a.plan = []estep{{err: limited(0)}, {err: limited(0)}, {}}
	res := h.ok(policy(), embedAsk())
	assert.Equal(t, 0, res.Served.Rank)
	assert.Equal(t, 3, res.Attempts)
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second}, h.timers.short())
}

// ---- a spent budget ----------------------------------------------------------------------

func embedFor(app string) model.EmbedRequest {
	r := embedAsk()
	r.Credentials = domain.SecretContext{App: app}
	return r
}

func TestASpentBudgetHoldsTheEndpointForTheAppOnEmbeddingsToo(t *testing.T) {
	h := newEHarness(t)
	h.a.plan = []estep{{err: spent()}, {err: spent()}}
	p := policy()
	res := h.ok(p, embedFor("shop"))
	assert.Equal(t, 1, res.Served.Rank)
	assert.Equal(t, 1, h.a.calls())
	assert.Empty(t, h.timers.short(), "no retries: the budget is spent")
	assert.Equal(t, model.ClassBudget, res.Fallbacks[0].Class)
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)), "the hold is the app's, not the breaker's")

	res = h.ok(p, embedFor("shop"))
	assert.Equal(t, 1, h.a.calls(), "held: passed over without being asked")
	assert.Equal(t, gateway.ReasonThrottled, res.Fallbacks[0].Reason)
	assert.Equal(t, model.ClassBudget, res.Fallbacks[0].Class)

	h.ok(p, embedFor("clinic"))
	assert.Equal(t, 2, h.a.calls(), "another app's budget is its own")

	h.timers.advance(gateway.BudgetHold)
	res = h.ok(p, embedFor("shop"))
	assert.Equal(t, 3, h.a.calls())
	assert.Equal(t, 0, res.Served.Rank, "asked again once the hold is over")
}

// A chat call's hold holds an embedding call of the same app on the same
// endpoint: one budget, one hold.
func TestTheBudgetHoldIsSharedWithChatCalls(t *testing.T) {
	h := newEHarness(t)
	h.a.genErr = spent()
	p := policy()
	var chatErr error
	for ev, err := range h.gw.Generate(context.Background(), p, askFor("shop")) {
		_ = ev
		if err != nil {
			chatErr = err
		}
	}
	require.NoError(t, chatErr, "beta served the chat call after alpha's budget was refused")

	res := h.ok(p, embedFor("shop"))
	assert.Equal(t, 0, h.a.calls(), "the endpoint is held for the app: the embedding was not even asked of it")
	assert.Equal(t, 1, res.Served.Rank)
	assert.Equal(t, gateway.ReasonThrottled, res.Fallbacks[0].Reason)
	assert.Equal(t, model.ClassBudget, res.Fallbacks[0].Class)
}

func TestEveryCandidateOutOfBudgetIsALimitForEmbeddingsToo(t *testing.T) {
	h := newEHarness(t)
	for _, p := range []*eprovider{h.a, h.b, h.c} {
		p.plan = []estep{{err: spent()}}
	}
	_, err := h.gw.Embed(context.Background(), policy(), embedFor("shop"))
	require.Error(t, err)
	l, ok := domain.ModelLimitOf(err)
	require.True(t, ok)
	assert.Equal(t, domain.CodeLimitBudget, l.Code)
	assert.Equal(t, 3, h.a.calls()+h.b.calls()+h.c.calls())
	h.gw.ReleaseBudget("shop")
	for _, p := range []*eprovider{h.a, h.b, h.c} {
		p.plan = nil
	}
	res := h.ok(policy(), embedFor("shop"))
	assert.Equal(t, 0, res.Served.Rank, "an operator's release ends the hold")
}

// ---- admission ------------------------------------------------------------------------------

func TestTheConcurrencyCapHoldsForEmbeddings(t *testing.T) {
	h := newEHarness(t)
	p := policy(func(c *domain.ModelConfig) { c.Limits = &domain.ModelLimits{MaxConcurrent: 1} })
	h.a.plan = []estep{{block: true}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan error, 1)
	go func() { _, err := h.gw.Embed(ctx, p, embedAsk()); first <- err }()
	select {
	case <-h.a.in:
	case <-time.After(waitFor):
		t.Fatal("the first call never started")
	}

	res := h.ok(p, embedAsk())
	assert.Equal(t, 1, res.Served.Rank, "the endpoint is full: the next candidate serves")
	require.Len(t, res.Fallbacks, 1)
	assert.Equal(t, "saturated", res.Fallbacks[0].Reason)
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)), "being busy is not failing")

	cancel()
	require.Error(t, <-first)
	assert.Equal(t, 0, h.ok(p, embedAsk()).Served.Rank, "the slot is free again")
}

func TestTheRateCapHoldsForEmbeddings(t *testing.T) {
	h := newEHarness(t)
	p := policy(func(c *domain.ModelConfig) { c.Limits = &domain.ModelLimits{PerMinute: 2} })
	for range 2 {
		assert.Equal(t, 0, h.ok(p, embedAsk()).Served.Rank)
	}
	res := h.ok(p, embedAsk())
	assert.Equal(t, 1, res.Served.Rank)
	assert.Equal(t, "saturated", res.Fallbacks[0].Reason)
	h.timers.advance(30 * time.Second)
	assert.Equal(t, 0, h.ok(p, embedAsk()).Served.Rank)
}

// ---- telemetry ---------------------------------------------------------------------------------

// An embedding attempt is a span of its own kind, arbor.llm.embed, carrying
// what the chat span carries: who served, what it used, what it cost.
func TestEmbeddingSpansCarryWhatServedAndWhatItCost(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	h := newEHarness(t, func(c *gateway.Config) { c.Tracer = tp.Tracer("test") })
	h.a.plan = []estep{{err: transient()}, {err: transient()}, {err: transient()}}
	h.b.plan = []estep{{model: "beta-2026", usage: &domain.Usage{Input: 1000}}}
	p := policy()
	p.Candidates[1].Provider = "cf"
	h.ok(p, embedAsk())

	spans := rec.Ended()
	require.Len(t, spans, 4, "three attempts on alpha, one on beta")
	attrs := func(i int) map[string]any {
		out := map[string]any{}
		for _, kv := range spans[i].Attributes() {
			out[string(kv.Key)] = kv.Value.AsInterface()
		}
		return out
	}
	for i := range 3 {
		a := attrs(i)
		assert.Equal(t, "arbor.llm.embed", spans[i].Name())
		assert.Equal(t, "anthropic", a["llm.provider"])
		assert.Equal(t, "alpha", a["llm.request_model"])
		assert.EqualValues(t, i+1, a["llm.attempt"])
		assert.Equal(t, "transient", a["llm.error_class"])
		assert.Equal(t, "failed", a["llm.outcome"])
		assert.Equal(t, codes.Error, spans[i].Status().Code)
	}
	served := attrs(3)
	assert.Equal(t, "arbor.llm.embed", spans[3].Name())
	assert.Equal(t, "beta-2026", served["llm.model"])
	assert.Equal(t, "cf", served["model.provider"])
	assert.Equal(t, "served", served["llm.outcome"])
	assert.EqualValues(t, 1000, served["llm.usage.input"])
	assert.EqualValues(t, 1000, served["cost.micros"])
	assert.Equal(t, "price_sheet", served["cost.source"])
	assert.NotContains(t, served, "llm.finish", "an embedding does not finish for a reason")
}

func TestEmbeddingCallsAreCountedAndPricedByTheSameMeters(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	h := newEHarness(t, func(c *gateway.Config) { c.Meter = mp.Meter("test") })
	h.a.plan = []estep{{usage: &domain.Usage{Input: 1000}}}
	h.ok(policy(), embedAsk())

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	sums := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if d, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, p := range d.DataPoints {
					sums[m.Name] += p.Value
				}
			}
		}
	}
	assert.EqualValues(t, 1, sums["arbor.llm.calls"])
	assert.EqualValues(t, 2000, sums["arbor.llm.cost_micros"])
}

// ---- the domain's embedder ---------------------------------------------------------------------

func TestTheGatewayEmbedderHoldsTheContractOverTheScriptedProvider(t *testing.T) {
	embedtest.Run(t, func(t *testing.T) embedtest.Harness {
		p := scripted.New("chat", nil)
		p.SetEmbedder(scripted.NewEmbedder().SetMaxChars(200))
		h := newEHarness(t, func(c *gateway.Config) { c.Providers = eproviders{"gamma": p} })
		pol := domain.ModelConfig{Model: "gamma", API: "chat"}.Policy()
		return embedtest.Harness{
			Embedder: gateway.NewEmbedder(h.gw, pol, domain.SecretContext{}), Dim: scripted.DefaultEmbedDim, Deterministic: true,
			Dimensions: 16, Long: strings.Repeat("word ", 60), LongLimit: "200",
		}
	})
}

// The gateway speaks the model's classes; the domain's embedder speaks the
// domain's codes: a caller that falls back to lexical search asks which.
func TestTheGatewayEmbedderSpeaksDomainErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		err       error
		code      string
		retryable bool
	}{
		"the model is down":           {transient(), domain.CodeUnavailable, true},
		"the credentials are wrong":   {classed(model.ClassAuth, 401), domain.CodeUnavailable, true},
		"the reply is unreadable":     {model.Malformed("p", "bad", nil), domain.CodeUnavailable, true},
		"the text is past the window": {classed(model.ClassContextLength, 400), domain.CodeInvalidParams, false},
		"the request is wrong":        {classed(model.ClassInvalid, 400), domain.CodeInvalidParams, false},
		"the content is refused":      {classed(model.ClassContentFilter, 400), domain.CodeInvalidParams, false},
		"the budget is spent":         {spent(), domain.CodeLimitBudget, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := newEHarness(t)
			for _, p := range []*eprovider{h.a, h.b, h.c} {
				p.plan = []estep{{err: tc.err}, {err: tc.err}, {err: tc.err}}
			}
			e := gateway.NewEmbedder(h.gw, policy(), domain.SecretContext{App: "shop"})
			_, err := e.Embed(context.Background(), domain.EmbedRequest{Inputs: []string{"x"}})
			require.Error(t, err)
			de := domain.As(err)
			require.NotNil(t, de, "%T: %v", err, err)
			assert.True(t, domain.HasCode(err, tc.code), "%s: %v", de.Code, err)
			assert.Equal(t, tc.retryable, de.Retryable)
		})
	}

	t.Run("a rate limit is a limit the caller may retry", func(t *testing.T) {
		h := newEHarness(t)
		for _, p := range []*eprovider{h.a, h.b, h.c} {
			p.plan = []estep{{err: limited(time.Hour)}}
		}
		_, err := gateway.NewEmbedder(h.gw, policy(), domain.SecretContext{}).Embed(context.Background(), domain.EmbedRequest{Inputs: []string{"x"}})
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeLimitRate), "%v", err)
		assert.True(t, domain.IsRetryable(err))
	})

	t.Run("an invalid request is refused before a model is asked", func(t *testing.T) {
		h := newEHarness(t)
		_, err := gateway.NewEmbedder(h.gw, policy(), domain.SecretContext{}).Embed(context.Background(), domain.EmbedRequest{Inputs: []string{""}})
		require.True(t, domain.HasCode(err, domain.CodeInvalidParams))
		assert.Zero(t, h.a.calls()+h.b.calls()+h.c.calls())
	})

	t.Run("the credentials are the app's", func(t *testing.T) {
		h := newEHarness(t)
		var seen domain.SecretContext
		h.gw = gateway.New(gateway.Config{Providers: spyProviders{h.a, &seen}, Breaker: h.breaker, Clock: h.timers, Timers: h.timers})
		_, err := gateway.NewEmbedder(h.gw, policy(), domain.SecretContext{App: "shop", Partition: "p1"}).Embed(context.Background(), domain.EmbedRequest{Inputs: []string{"x"}})
		require.NoError(t, err)
		assert.Equal(t, domain.SecretContext{App: "shop", Partition: "p1"}, seen)
	})
}

// spyProviders is a ScopedProviders that says whose credentials it was asked for.
type spyProviders struct {
	p    model.Provider
	seen *domain.SecretContext
}

func (s spyProviders) For(context.Context, domain.ModelConfig) (model.Provider, error) {
	return s.p, nil
}
func (s spyProviders) ForIn(_ context.Context, in domain.SecretContext, _ domain.ModelConfig) (model.Provider, error) {
	*s.seen = in
	return s.p, nil
}
