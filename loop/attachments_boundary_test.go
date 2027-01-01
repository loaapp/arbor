package loop_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/anthropic"
	"github.com/loaapp/arbor/store/memory"
)

// bindingServer is the Messages API as far as a thinking block's binding goes
// (model/anthropic/binding_test.go's scripted refusal, with the check itself):
// a thinking block's signature is a digest of the messages before it, and a
// request in which they changed is refused with the bound-block message, unless
// the request asks to drop the blocks that fail (block_binding drop_block).
type bindingServer struct {
	t *testing.T

	mu       sync.Mutex
	bodies   []map[string]any // every request, as decoded
	refused  int              // requests refused for a bound block
	dropped  int              // requests that asked to drop what fails
	answered int              // requests answered
}

const boundMessage = `{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: Invalid ` + "`signature`" + ` in ` + "`thinking`" + ` block. The block is bound to a different conversation. Remove the block, or set ` + "`thinking.block_binding.prefix_mismatch_behavior`" + ` to \"drop_block\"."}}`

func canon(v any) string { b, _ := json.Marshal(v); return string(b) }

// bind is what a thinking block is bound to: the content before it, a cache
// mark aside (a mark is about the cache, not the content).
func bind(messages []any) string {
	var strip func(v any) any
	strip = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			out := map[string]any{}
			for k, e := range x {
				if k != "cache_control" {
					out[k] = strip(e)
				}
			}
			return out
		case []any:
			out := make([]any, len(x))
			for i, e := range x {
				out[i] = strip(e)
			}
			return out
		}
		return v
	}
	sum := sha256.Sum256([]byte(canon(strip(messages))))
	return hex.EncodeToString(sum[:])
}

func (s *bindingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	require.NoError(s.t, json.Unmarshal(raw, &body))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bodies = append(s.bodies, body)
	messages, _ := body["messages"].([]any)
	drop := false
	if th, ok := body["thinking"].(map[string]any); ok {
		if bb, ok := th["block_binding"].(map[string]any); ok && bb["prefix_mismatch_behavior"] == "drop_block" {
			drop = true
			s.dropped++
		}
	}
	for i, m := range messages {
		content, _ := m.(map[string]any)["content"].([]any)
		for _, b := range content {
			blk, _ := b.(map[string]any)
			if blk["type"] == "thinking" && blk["signature"] != bind(messages[:i]) && !drop {
				s.refused++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(400)
				io.WriteString(w, boundMessage)
				return
			}
		}
	}
	s.answered++
	sig := bind(messages)
	thinking := `{"type":"thinking","thinking":"hm","signature":"` + sig + `"}`
	var rest, stop string
	switch s.answered % 2 {
	case 1: // the first call of a turn calls a tool
		rest, stop = `{"type":"tool_use","id":"toolu_`+sig[:8]+`","name":"echo","input":{"text":"x"}}`, "tool_use"
	default:
		rest, stop = `{"type":"text","text":"seen"}`, "end_turn"
	}
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[`+thinking+`,`+rest+`],"stop_reason":"`+stop+`","usage":{"input_tokens":5,"output_tokens":2}}`)
}

// anthropicGen is the loop's Generator over the real Anthropic provider.
type anthropicGen struct{ p model.Provider }

func (g anthropicGen) Generate(ctx context.Context, _ domain.ModelPolicy, req model.Request) iter.Seq2[model.Event, error] {
	req.Model, req.Reasoning = "claude-sonnet-5-5", "medium"
	return func(yield func(model.Event, error) bool) {
		for ev, err := range g.p.Generate(ctx, req) {
			if ev.Response != nil {
				ev.Response.Served = domain.Served{Provider: "anthropic", Model: req.Model}
			}
			if !yield(ev, err) {
				return
			}
		}
	}
}

// The turn's calls carry the file, byte for byte, so the provider's cache
// holds; the turn after holds an index entry where the bytes were, and a
// thinking block that was bound to the bytes is never sent to be refused:
// the loop leaves it out once its attachment is an index line. The provider's
// own retry (drop_block) stays for what the loop cannot foresee; here it has
// nothing to do.
func TestAttachmentTurnBoundaryDropsBoundThinking(t *testing.T) {
	srv := &bindingServer{t: t}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	p, err := anthropic.New(model.Endpoint{BaseURL: hs.URL, HTTPClient: hs.Client()})
	require.NoError(t, err)

	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts; c.Generator = anthropicGen{p} })
	photo, err := arts.Put(context.Background(), h.ses.ID, "image/png", fakePNG(3000), "u1", t0)
	require.NoError(t, err)
	noDeltas := func(tc *domain.Activation) { tc.Deltas = nil } // the scripted server answers whole messages

	// turn one: a tool round, so two calls carry the file
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, attached("what is this?", [2]string{photo.Ref, "p.png"}))}, noDeltas)))
	require.Equal(t, 2, srv.answered)
	first, second := srv.bodies[0]["messages"].([]any), srv.bodies[1]["messages"].([]any)
	assert.Contains(t, canon(first[0]), `"type":"image"`, "the first call carries the file")
	assert.Equal(t, canon(first[0]), canon(second[0]), "the second call of the turn carries the same bytes: the cache prefix is byte-identical")
	assert.Contains(t, canon(second[0]), `"cache_control"`, "the breakpoint is after the turn's last attachment")
	// the attachment's mark sits beside the defaults, never in place of them
	for i, body := range srv.bodies[:2] {
		msgs := body["messages"].([]any)
		last := msgs[len(msgs)-1].(map[string]any)["content"].([]any)
		assert.Contains(t, canon(body["system"]), `"cache_control"`, "call %d: the system's end is marked", i)
		assert.Contains(t, canon(last[len(last)-1]), `"cache_control"`, "call %d: the newest message is marked", i)
		assert.LessOrEqual(t, strings.Count(canon(body), `"cache_control"`), 4)
	}

	// turn two: the file is an index line, and nothing is refused
	h.commitCheckpoints()
	h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"and now?"}`)}, noDeltas)))
	require.Equal(t, 4, srv.answered, "turn two's two calls were answered")
	third := srv.bodies[2]["messages"].([]any)
	assert.NotContains(t, canon(third[0]), `"type":"image"`, "an index entry where the bytes were")
	assert.Contains(t, canon(third[0]), "ref "+photo.Ref)
	assert.NotContains(t, canon(third), `"type":"thinking"`, "the reasoning that was bound to the bytes is not sent")
	assert.Zero(t, srv.refused, "no request is refused for a bound block")
	assert.Zero(t, srv.dropped, "and none has to ask the API to drop one")
	assert.Equal(t, 4, len(srv.bodies), "one request per call, none repeated")
	assert.Contains(t, canon(srv.bodies[3]["messages"]), `"type":"thinking"`, "within turn two its own reasoning is carried")
}
