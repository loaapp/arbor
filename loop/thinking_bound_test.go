package loop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// tailSource is a tool source with no tools whose context text is the
// dynamic tail of every call, a different one each time (a window the modules
// rewrite: the workspace's repositories, working memory).
type tailSource struct{ n *int }

func (tailSource) Tools(context.Context, domain.Agent, []string) ([]domain.LoopTool, error) {
	return nil, nil
}

func (s tailSource) Context(context.Context, domain.Agent) (string, error) {
	*s.n++
	return fmt.Sprintf("tail of call %d", *s.n), nil
}

// wireOf is the items as the wire carries them.
func wireOf(t *testing.T, items []domain.Item) []string {
	t.Helper()
	out := make([]string, len(items))
	for i, it := range items {
		raw, err := json.Marshal(it)
		require.NoError(t, err)
		out[i] = string(raw)
	}
	return out
}

// A provider that binds a thinking block to the content before it (the
// Anthropic models of preserved thinking) refuses a request in which that
// content changed: the tail the call carried after the last tool result must
// stay where it was sent once a thinking block follows it. Over four calls,
// the content before each reasoning item is the same in every later request.
func TestAppendOnlyHistoryBeforeABoundThinkingBlock(t *testing.T) {
	n := 0
	h := newHarness(t, func(c *loop.Config) { c.Sources = []loop.ToolSource{tailSource{&n}} })
	h.gw.plan = []reply{
		{reasoning: true, bound: true, calls: []domain.Item{call("c1", "echo", `{"n":1}`)}},
		{reasoning: true, bound: true, calls: []domain.Item{call("c2", "echo", `{"n":2}`)}},
		{reasoning: true, bound: true, calls: []domain.Item{call("c3", "echo", `{"n":3}`)}},
		{reasoning: true, bound: true, text: "done"},
	}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"go"}`)})))
	reqs := h.gw.requests()
	require.Len(t, reqs, 4)
	// Call i answered request i with a thinking block bound to everything
	// request i carried, tail included: every later request begins with it.
	for i := 0; i < 3; i++ {
		sent := wireOf(t, reqs[i].Items)
		for j := i + 1; j < 4; j++ {
			require.GreaterOrEqual(t, len(reqs[j].Items), len(sent))
			assert.Equal(t, sent, wireOf(t, reqs[j].Items[:len(sent)]), "request %d changed what request %d carried before its thinking block", j+1, i+1)
		}
	}
	last := reqs[3].Items
	var tails []string
	for _, it := range last {
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleSystem {
			tails = append(tails, it.Text())
		}
	}
	assert.Equal(t, []string{"tail of call 1", "tail of call 2", "tail of call 3", "tail of call 4"}, tails, "each call's tail stays where it was sent, the newest at the end")
}

// A model that binds nothing (a response not marked Bound) is sent what it
// always was: the tail only at the end of the call it belongs to, never
// kept in the history.
func TestTheTailIsNotKeptForAModelThatBindsNothing(t *testing.T) {
	n := 0
	h := newHarness(t, func(c *loop.Config) { c.Sources = []loop.ToolSource{tailSource{&n}} })
	h.gw.plan = []reply{
		{reasoning: true, calls: []domain.Item{call("c1", "echo", `{}`)}},
		{reasoning: true, calls: []domain.Item{call("c2", "echo", `{"n":2}`)}},
		{text: "done"},
	}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"go"}`)})))
	reqs := h.gw.requests()
	require.Len(t, reqs, 3)
	for i, req := range reqs {
		var tails []string
		for _, it := range req.Items {
			if it.Kind() == domain.ItemMessage && it.Role == domain.RoleSystem {
				tails = append(tails, it.Text())
			}
		}
		assert.Equal(t, []string{fmt.Sprintf("tail of call %d", i+1)}, tails)
	}
}
