package anthropic_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/model"
)

const boundRefusal = `{"type":"error","error":{"type":"invalid_request_error","message":"messages.7.content.0: Invalid ` + "`signature`" + ` in ` + "`thinking`" + ` block. The block is bound to a different conversation. Remove the block, or set ` + "`thinking.block_binding.prefix_mismatch_behavior`" + ` to \"drop_block\"."}}`

func thinkingReply(model string) string {
	return `{"id":"msg_1","type":"message","role":"assistant","model":"` + model + `","content":[{"type":"thinking","thinking":"hm","signature":"sig"},{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`
}

// Only the models the docs name bind a thinking block to its prefix, and a
// response says so (model.Response.Bound) when it carries one.
func TestOnlyBindingModelsMarkTheirReasoningBound(t *testing.T) {
	for id, bound := range map[string]bool{
		"claude-sonnet-5-6": true, "us.anthropic.claude-sonnet-5-6": true, "claude-sonnet-5-5": true,
		"claude-haiku-5-5": true, "claude-opus-5-5": true, "claude-opus-5-6": true,
		"claude-fable-5-2": true, "claude-fable-5-1": true, "claude-mythos-5-2": true,
		"claude-sonnet-5": false, "claude-opus-5": false, "claude-opus-4-8": false, "claude-haiku-4-5": false, "m": false,
	} {
		s := serve(t, "application/json", thinkingReply(id))
		resp := generate(t, s.provider(), ask())
		assert.Equal(t, bound, resp.Bound, id)
	}
	s := serve(t, "application/json", message("end_turn", `{"type":"text","text":"x"}`))
	req := ask()
	req.Model = "claude-sonnet-5-6"
	assert.False(t, generate(t, s.provider(), req).Bound, "no thinking block, nothing bound")
}

// A refusal that says a block is bound to a different conversation is asked
// again once, dropping the blocks the API cannot check.
func TestABoundThinkingRefusalIsAskedAgainDroppingBlocks(t *testing.T) {
	for _, stream := range []bool{false, true} {
		ok := text("fine")
		if stream {
			ok = sse(started, ended, stopped)
		}
		s := serveReplies(t, "application/json", reply{status: 400, body: boundRefusal}, reply{body: ok})
		req := askModel("claude-sonnet-5-6")
		req.Reasoning, req.Stream = "medium", stream
		generate(t, s.provider(), req)
		require.Equal(t, 2, s.sent(), "stream %v", stream)
		assert.Empty(t, s.header(0).Values("anthropic-beta"), "the first call asks for nothing")
		assert.Contains(t, s.header(1).Values("anthropic-beta"), "thinking-binding-controls-2026-08-01")
		var thinking map[string]any
		require.NoError(t, json.Unmarshal([]byte(s.field(1, "thinking")), &thinking))
		assert.Equal(t, "adaptive", thinking["type"])
		assert.Equal(t, map[string]any{"prefix_mismatch_behavior": "drop_block"}, thinking["block_binding"])
		assert.NotContains(t, s.field(0, "thinking"), "block_binding")
	}
}

// Narrow: another 400, a model that binds nothing, a request that thinks on
// a budget, and a second refusal are none of them asked again.
func TestOnlyTheBoundThinkingRefusalIsAskedAgain(t *testing.T) {
	other := `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: too large"}}`
	for name, tc := range map[string]struct {
		model, reasoning, body string
	}{
		"another refusal":         {"claude-sonnet-5-6", "medium", other},
		"a model that binds none": {"claude-sonnet-5", "medium", boundRefusal},
		"a thinking budget":       {"claude-haiku-4-5", "medium", boundRefusal},
	} {
		s := serveReplies(t, "application/json", reply{status: 400, body: tc.body}, reply{body: text("fine")})
		req := askModel(tc.model)
		req.Reasoning = tc.reasoning
		_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
		require.Error(t, err, name)
		assert.Equal(t, 1, s.sent(), name)
	}
	s := serveReplies(t, "application/json", reply{status: 400, body: boundRefusal})
	req := askModel("claude-sonnet-5-6")
	req.Reasoning = "medium"
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.Error(t, err)
	assert.Equal(t, 2, s.sent(), "once, never again")
}

// What a request carries is what it was: no beta header and no
// block_binding unless the refusal came first.
func TestARequestThatBindsNothingCarriesNoBindingSetting(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := askModel("claude-sonnet-5-6")
	req.Reasoning = "medium"
	generate(t, s.provider(), req)
	assert.Empty(t, s.header(0).Values("anthropic-beta"))
	assert.NotContains(t, s.field(0, "thinking"), "block_binding")
}
