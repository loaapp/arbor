package anthropic_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// A request that marks no breakpoint of its own is cached by default: the
// end of the system blocks (the tools before them stay unmarked) and the
// end of the newest message, at the API's five minutes (no TTL named).
func TestThePromptPrefixIsCachedByDefault(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask(domain.UserText("hi"), domain.FunctionCall("c1", "lookup", `{}`), domain.FunctionResult("c1", "lookup", "found"))
	req.Instructions = "You answer briefly."
	req.Tools = []model.Tool{lookup}
	generate(t, s.provider(), req)
	assert.JSONEq(t, `[{"type":"text","text":"You answer briefly.","cache_control":{"type":"ephemeral"}}]`, s.field(0, "system"))
	assert.JSONEq(t, `[{"name":"lookup","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}]`, s.field(0, "tools"),
		"the tools are part of the system mark's prefix")
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"hi"}]},
		{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"lookup","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"found","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(0, "messages"))
	assert.Equal(t, 2, strings.Count(s.body(0), `"cache_control"`))
	assert.NotContains(t, s.body(0), `"ttl"`, "the default five minutes; no one-hour write")
}

// With no system text, the last tool carries the prefix's mark.
func TestWithNoSystemTextTheLastToolIsMarked(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.Tools = []model.Tool{lookup, {Name: "bare"}}
	generate(t, s.provider(), req)
	assert.JSONEq(t, `[
		{"name":"lookup","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}},
		{"name":"bare","input_schema":{"type":"object","properties":{}},"cache_control":{"type":"ephemeral"}}]`, s.field(0, "tools"))
	assert.False(t, s.has(0, "system"))
	assert.JSONEq(t, `[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]`, s.field(0, "messages"))
}

// A request's own breakpoint wins: it is sent alone, and the default marks
// nothing.
func TestARequestsOwnBreakpointIsTheOnlyMark(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask(userParts(domain.Part{Type: domain.PartInputText, Text: "Catalog.", PromptCacheBreakpoint: breakpoint}),
		domain.AssistantText("Noted."), domain.UserText("hi"))
	req.Instructions = "You answer briefly."
	req.Tools = []model.Tool{lookup}
	generate(t, s.provider(), req)
	assert.JSONEq(t, `[{"type":"text","text":"You answer briefly."}]`, s.field(0, "system"))
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"Catalog.","cache_control":{"type":"ephemeral"}}]},
		{"role":"assistant","content":[{"type":"text","text":"Noted."}]},
		{"role":"user","content":[{"type":"text","text":"hi"}]}
	]`, s.field(0, "messages"))
	assert.Equal(t, 1, strings.Count(s.body(0), `"cache_control"`))
}

// The API takes at most four breakpoints: a request's four are sent as they
// are, and a fifth is refused before anything is sent, as the API would.
func TestARequestMarksAtMostFourBreakpoints(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	marked := func(n int) model.Request {
		var parts []domain.Part
		for range n {
			parts = append(parts, domain.Part{Type: domain.PartInputText, Text: "x", PromptCacheBreakpoint: breakpoint})
		}
		req := ask(userParts(parts...))
		req.Instructions = "You answer briefly."
		return req
	}
	generate(t, s.provider(), marked(4))
	assert.Equal(t, 4, strings.Count(s.body(0), `"cache_control"`), "the request's own four, and no default beside them")
	me := invalid(t, s, marked(5))
	assert.Contains(t, me.Error(), "at most 4")
}

// A breakpoint that asks to sit beside the defaults (Mode "with_defaults",
// what the loop puts after a turn's last attachment) does not switch them
// off: the system's end, the attachment and the newest message are all
// marked. Where the mark is on the newest message's last block already,
// it is one mark.
func TestABreakpointBesideTheDefaultsKeepsThem(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	beside := &domain.PromptCacheBreakpoint{Mode: domain.CacheWithDefaults}
	req := ask(userParts(domain.Part{Type: domain.PartInputText, Text: "look at this", PromptCacheBreakpoint: beside}),
		domain.AssistantText("Noted."), domain.UserText("and now?"))
	req.Instructions = "You answer briefly."
	generate(t, s.provider(), req)
	assert.JSONEq(t, `[{"type":"text","text":"You answer briefly.","cache_control":{"type":"ephemeral"}}]`, s.field(0, "system"))
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"look at this","cache_control":{"type":"ephemeral"}}]},
		{"role":"assistant","content":[{"type":"text","text":"Noted."}]},
		{"role":"user","content":[{"type":"text","text":"and now?","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(0, "messages"))
	assert.Equal(t, 3, strings.Count(s.body(0), `"cache_control"`))
}

// Within the API's four marks the defaults come first: a request with more
// marks beside the defaults than fit is sent without the surplus ones.
func TestTheDefaultsAreKeptBeforeMarksBesideThem(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	beside := &domain.PromptCacheBreakpoint{Mode: domain.CacheWithDefaults}
	var parts []domain.Part
	for range 3 {
		parts = append(parts, domain.Part{Type: domain.PartInputText, Text: "x", PromptCacheBreakpoint: beside})
	}
	req := ask(userParts(parts...), domain.AssistantText("Noted."), domain.UserText("hi"))
	req.Instructions = "You answer briefly."
	generate(t, s.provider(), req)
	assert.Contains(t, string(s.field(0, "system")), `"cache_control"`)
	assert.LessOrEqual(t, strings.Count(s.body(0), `"cache_control"`), 4)
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"x"},{"type":"text","text":"x"},{"type":"text","text":"x"}]},
		{"role":"assistant","content":[{"type":"text","text":"Noted."}]},
		{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(0, "messages"), "the marks beside the defaults are the ones left off")
}
