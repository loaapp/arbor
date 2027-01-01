package loop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// window is the request of one model call as the window sources build it,
// in order (pipeline.window): the instructions, the items, the tools offered
// and the tool choice, and what the digest counts of it (whether the modules
// added notes, the working-memory entries shown).
type window struct {
	instructions string
	items        []domain.Item
	tools        []model.Tool
	toolChoice   string
	notes        bool
	// stable is how many of items the conversation made (windowConversation);
	// every item after them is the call's dynamic tail.
	stable int
	memory []domain.MemoryEntry
	// epochs is the epoch (the turn) of each of the first len(epochs) items:
	// what resolveAttachments reads to tell this turn's from an earlier one's.
	epochs []int64
}

// request is the model's view of the conversation: the window, what this
// run journaled, what is pending, and the dynamic tail (the modules' text,
// the notes among it), which is never journaled (model.md §9); each part a
// window source, in the table's order.
func (r *run) request(ctx context.Context, policy domain.ModelPolicy) (model.Request, *domain.StepDigest) {
	w := &window{instructions: r.req.Instructions}
	for _, s := range pipeline.window {
		s.fn(ctx, r, w)
	}
	r.gen.tail = append([]domain.Item(nil), w.items[min(w.stable, len(w.items)):]...)
	// a file a message or a result names by its handle is handed to the model
	// as itself on the turn it arrived in and as an index line after it
	sent, recorded := r.resolveAttachments(ctx, w.items, w.epochs, r.turnEpoch(), true)
	req := model.Request{Instructions: w.instructions, Items: sent, Stream: r.req.Turn.Deltas != nil, ToolChoice: w.toolChoice, Tools: w.tools}
	if r.typed() {
		// a typed reply (reply.go): every call asks for the schema, and none
		// streams, so no fragment reaches the client
		req.Format, req.Schema, req.Stream = model.FormatSchema, r.replySchema(), false
	}
	digest := r.digestWith(req, r.wire.marshalAs(req.Items, recorded), policy, domain.DigestItems{History: len(r.conv.history), Journal: len(r.conv.journal), Pending: len(r.conv.pending), Total: len(w.items)}, w.notes, len(w.memory))
	digest.PrefixHash = prefixHash(req.Instructions, r.conv.history, r.cfg.voices)
	return req, digest
}

// windowConversation is the window, what this run journaled and what is
// pending, as the model reads them (a window source, the first).
func windowConversation(_ context.Context, r *run, w *window) {
	items := make([]domain.Item, 0, len(r.conv.history)+len(r.conv.journal)+len(r.conv.pending)+1)
	items = append(items, r.conv.history...)
	items = append(items, r.conv.journal[r.conv.journalFrom:]...)
	items = append(items, r.conv.pending...)
	var epochs []int64 // nil when not known: every item is the turn's, and every file is sent
	if len(r.conv.epochs) == len(r.conv.history) {
		epochs = append(make([]int64, 0, len(items)), r.conv.epochs...)
		for len(epochs) < len(items) {
			epochs = append(epochs, r.agent.Epoch)
		}
	}
	w.items, w.epochs = forModelEpochs(items, epochs, r.cfg.voices)
	w.stable = len(w.items)
}

// windowModules is what the tool sources and the modules add (the memory
// module's notes and index), one system item each (a window source).
func windowModules(ctx context.Context, r *run, w *window) {
	sources := r.sourcesTail(ctx)
	w.notes = len(sources) > 0
	w.items = append(w.items, sources...)
}

// windowTools is the tool catalog the call is offered (a window source, the
// last): the table's offered tools, less recall while there is nothing to
// recall; with tools off for the call (an exhausted budget's one call, the
// closing call) the choice is none. The directive says "answer now, without
// calling any tools"; a provider would otherwise still let the model call
// one, and the turn would end without a reply (tools must stay offered: a
// provider rejects tool history without tool definitions).
func windowTools(ctx context.Context, r *run, w *window) {
	if r.end.exhausted > 0 || r.end.final != nil {
		w.toolChoice = model.ToolChoiceNone
	}
	for _, t := range r.tools.offered() {
		if t.Name == recallToolName && len(w.memory) == 0 && !r.memory.moduleRecall {
			continue // nothing to recall yet; do not invite a call that would learn nothing
		}
		if t.Name == domain.RunToolName {
			t = r.refreshProgramTool(ctx, t) // the tools a program may call this call
		}
		w.tools = append(w.tools, model.Tool{Name: t.Name, Description: t.Description, Parameters: t.Parameters})
	}
}

// sourcesTail is the text the tool sources that are ContextSources add to
// the window this call, one system item each.
func (r *run) sourcesTail(ctx context.Context) []domain.Item {
	var out []domain.Item
	sources := r.e.cfg.Sources
	if r.e.cfg.Modules != nil {
		sources = append([]ToolSource{r.e.cfg.Modules}, sources...)
	}
	for _, src := range sources {
		cs, ok := src.(ContextSource)
		if !ok {
			continue
		}
		text, err := cs.Context(ctx, r.agentNow()) // the state as this turn has it (a module's pins)
		if err != nil {
			r.log.WarnContext(ctx, "a tool source's context is unavailable; this call runs without it", slog.Any("error", err))
			continue
		}
		if text != "" {
			out = append(out, domain.SystemText(text))
		}
	}
	return out
}

// prefixHash is domain.StepDigest.PrefixHash: the instructions and the
// window's head (the pinned summary and the oldest item kept), rendered as
// the model reads them; "" without a history.
func prefixHash(instructions string, history []domain.Item, v *voices) string {
	head := 1
	if len(history) > 0 && domain.IsCompaction(history[0]) {
		head = 2
	}
	head = min(head, len(history))
	if head == 0 {
		return ""
	}
	h := sha256.New()
	h.Write([]byte(instructions))
	for _, it := range forModel(history[:head], v) {
		h.Write([]byte{0})
		h.Write(mustJSON(it))
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// digestOf is what the model was shown, hashed and counted (§11).
func (r *run) digestOf(req model.Request, policy domain.ModelPolicy, counts domain.DigestItems, notes bool, memory int) *domain.StepDigest {
	return r.digestWith(req, nil, policy, counts, notes, memory)
}

// digestWith is digestOf given the JSON of req's items (itemWire.marshal),
// nil to marshal them here.
func (r *run) digestWith(req model.Request, raws []json.RawMessage, policy domain.ModelPolicy, counts domain.DigestItems, notes bool, memory int) *domain.StepDigest {
	ctxHash := sha256.New()
	ctxHash.Write([]byte(req.Instructions))
	chars := len(req.Instructions)
	for i, it := range req.Items {
		var raw json.RawMessage
		if raws != nil {
			raw = raws[i]
		} else {
			raw = mustJSON(it)
		}
		ctxHash.Write([]byte{0})
		ctxHash.Write(raw)
		chars += domain.ItemChars(it)
	}
	toolsHash := sha256.New()
	names := make([]string, 0, len(req.Tools))
	schemas := make([]string, 0, len(req.Tools))
	for _, t := range req.Tools {
		names = append(names, t.Name)
		schemas = append(schemas, schemaHash(t.Parameters))
		toolsHash.Write([]byte(t.Name))
		toolsHash.Write([]byte{0})
		toolsHash.Write(t.Parameters)
		toolsHash.Write([]byte{0})
		chars += toolChars(t.Name, t.Description, t.Parameters)
	}
	candidates := make([]string, 0, len(policy.Candidates))
	for _, c := range policy.Candidates {
		candidates = append(candidates, c.Model)
	}
	return &domain.StepDigest{
		ContextHash: hex.EncodeToString(ctxHash.Sum(nil))[:32], ToolsHash: hex.EncodeToString(toolsHash.Sum(nil))[:32],
		Items: counts, Chars: chars, Tools: names, ToolSchemas: schemas, Candidates: candidates, Notes: notes, Memory: memory, Withheld: r.conv.withheld,
	}
}

// turnEpoch is the epoch the turn the model is answering began at: the
// resumed turn's first step's, else the claim's. An item of an earlier epoch
// is an earlier turn's.
func (r *run) turnEpoch() int64 {
	if len(r.conv.resumeSteps) > 0 {
		return r.conv.resumeSteps[0].Epoch
	}
	return r.agent.Epoch
}
