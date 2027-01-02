// Package retrievertest is the contract suite of the retrieval seam
// (docs/2026-12-26-design-embeddings.md §12.1, §12.2): Run holds every
// domain.Retriever to the same behaviour, so that "passes the suite" is what a
// conforming backend is, and Memory is the in-memory retriever every
// abstraction needs, with the failure modes a real backend has.
//
// The suite proves the halves of §12.2 a backend owns: a search in one
// namespace returns nothing of another; a Filter is honoured, so that the
// module's re-check is a defence and not a repair; a delete by source leaves
// nothing searchable; an upsert of the same hash is idempotent; a result
// names only ids it was given. It uses literal vectors of three components
// and the one word "needle", so it needs no embedder.
package retrievertest

import (
	"context"
	"math"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Harness is what an implementation hands the suite.
type Harness struct {
	// Retriever is the backend under test, empty.
	Retriever domain.Retriever
	// SetDown makes every call answer unavailable (true) or serve again;
	// nil skips the failure groups.
	SetDown func(down bool)
	// FailNext makes the next n calls fail as unavailable with no effect;
	// nil skips its group.
	FailNext func(n int)
	// FailNextAfterApply makes the next n writes take effect and then answer
	// unavailable, a reply lost; nil skips its group.
	FailNextAfterApply func(n int)
}

// Run holds a backend to the contract: each group is a test of its own that
// fails alone and says what to fix. open returns a fresh, empty harness.
func Run(t *testing.T, open func(t *testing.T) Harness) {
	t.Helper()
	groups := []struct {
		name string
		fn   func(*testing.T, Harness)
	}{
		{"NamespacesAreIsolated", isolated},
		{"AFilterIsHonoured", filtered},
		{"AResultNamesOnlyWhatWasGivenAndIsRanked", resultShape},
		{"KBoundsTheResult", kBound},
		{"TheVectorModeRanksByCosine", vectorOrder},
		{"TheLexicalModeFindsWords", lexicalMode},
		{"TheHybridModeFindsBoth", hybridMode},
		{"DeleteRemovesWhatItChooses", deletes},
		{"AnUpsertOfTheSameHashIsIdempotent", idempotent},
		{"AnUpsertOfAnotherHashReplacesTheDocument", replaces},
		{"TheBackendKeepsACopy", copies},
		{"BadInputIsRefusedAndWritesNothing", badInput},
		{"ADoneContextIsUnavailable", doneContext},
		{"ADownBackendIsUnavailableAndChangesNothing", down},
		{"ACallThatFailsFirstChangesNothing", failsFirst},
		{"AWriteWhoseReplyWasLostIsRetriedToTheSameState", replyLost},
		{"Concurrency", concurrency},
	}
	for _, g := range groups {
		t.Run(g.name, func(t *testing.T) {
			h := open(t)
			require.NotNil(t, h.Retriever, "the harness has a retriever")
			g.fn(t, h)
		})
	}
}

var ctx = context.Background()

func ns(t *testing.T, kind string) domain.Namespace {
	t.Helper()
	n, err := domain.NewNamespace("care", "blue", kind)
	require.NoError(t, err)
	return n
}

// doc is a document made for the backend's capabilities: its words when the
// backend takes text, its vector when it takes vectors. Every document says
// "needle", so a lexical search reaches all of them.
func doc(c domain.RetrieverCaps, id string, vec []float32, meta map[string]string) domain.Doc {
	d := domain.Doc{ID: id, Hash: "h-" + id, Meta: meta}
	if c.TextIn {
		d.Text = "needle " + id
	}
	if c.VectorIn {
		d.Vector = vec
	}
	return d
}

// query is a search that reaches every document doc makes: by vector when the
// backend has the mode, else by words.
func query(c domain.RetrieverCaps, n domain.Namespace, f domain.Filter, k int) domain.Query {
	q := domain.Query{Namespace: n, Filter: f, K: k, Mode: domain.ModeLexical}
	if c.Vector {
		q.Mode = domain.ModeVector
	}
	if c.TextIn {
		q.Text = "needle"
	}
	if c.VectorIn {
		q.Vector = []float32{1, 0.3, 0.1}
	}
	return q
}

func search(t *testing.T, r domain.Retriever, q domain.Query) []domain.Match {
	t.Helper()
	ms, err := r.Search(ctx, q)
	require.NoError(t, err)
	return ms
}

func ids(ms []domain.Match) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.ID
	}
	return out
}

func upsert(t *testing.T, r domain.Retriever, n domain.Namespace, docs ...domain.Doc) int {
	t.Helper()
	w, err := r.Upsert(ctx, n, docs)
	require.NoError(t, err)
	return w
}

func count(t *testing.T, r domain.Retriever, n domain.Namespace, f domain.Filter) int {
	t.Helper()
	c, err := r.Count(ctx, n, f)
	require.NoError(t, err)
	return c
}

func isolated(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	a, b, empty := ns(t, "notes"), ns(t, "docs"), ns(t, "none")
	other, err := domain.NewNamespace("care", "green", "notes") // the same kind of another partition
	require.NoError(t, err)
	upsert(t, r, a, doc(c, "a1", []float32{1, 0.1, 0}, nil), doc(c, "a2", []float32{1, 0.2, 0}, nil))
	upsert(t, r, b, doc(c, "b1", []float32{1, 0.3, 0}, nil))
	upsert(t, r, other, doc(c, "g1", []float32{1, 0.4, 0}, nil))

	assert.ElementsMatch(t, []string{"a1", "a2"}, ids(search(t, r, query(c, a, nil, 10))))
	assert.Equal(t, []string{"b1"}, ids(search(t, r, query(c, b, nil, 10))))
	assert.Equal(t, []string{"g1"}, ids(search(t, r, query(c, other, nil, 10))), "a partition is a namespace of its own")
	assert.Empty(t, search(t, r, query(c, empty, nil, 10)), "a namespace nobody wrote is empty, not an error")
	assert.Equal(t, 2, count(t, r, a, nil))
	assert.Equal(t, 1, count(t, r, b, nil))
	assert.Equal(t, 0, count(t, r, empty, nil))

	// the same id in two namespaces is two documents
	upsert(t, r, b, doc(c, "a1", []float32{0, 1, 0}, nil))
	assert.Equal(t, 2, count(t, r, a, nil))
	assert.Equal(t, 2, count(t, r, b, nil))
	_, err = r.Delete(ctx, b, domain.Selector{IDs: []string{"a1"}})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"a1", "a2"}, ids(search(t, r, query(c, a, nil, 10))), "deleting in one namespace leaves the other's")
}

func filtered(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	if !c.Filter {
		t.Skip("the backend does not honour a filter: the module over-fetches and filters (§12.2)")
	}
	n := ns(t, "notes")
	upsert(t, r, n,
		doc(c, "x1", []float32{1, 0.1, 0}, map[string]string{"scope": "x", "owner": "ann"}),
		doc(c, "x2", []float32{1, 0.2, 0}, map[string]string{"scope": "x", "owner": "bob"}),
		doc(c, "y1", []float32{1, 0.3, 0}, map[string]string{"scope": "y", "owner": "ann"}),
		doc(c, "z1", []float32{1, 0.4, 0}, map[string]string{"scope": "z"}),
		doc(c, "bare", []float32{1, 0.5, 0}, nil))

	got := func(f domain.Filter) []string { return ids(search(t, r, query(c, n, f, 10))) }
	assert.ElementsMatch(t, []string{"x1", "x2"}, got(domain.Filter{"scope": {"x"}}))
	assert.ElementsMatch(t, []string{"x1", "x2", "y1"}, got(domain.Filter{"scope": {"x", "y"}}), "a key's values are alternatives")
	assert.ElementsMatch(t, []string{"x1"}, got(domain.Filter{"scope": {"x"}, "owner": {"ann"}}), "keys are all required")
	assert.ElementsMatch(t, []string{"x1", "y1"}, got(domain.Filter{"owner": {"ann"}}))
	assert.Empty(t, got(domain.Filter{"scope": {"nothing"}}))
	assert.Empty(t, got(domain.Filter{"owner": {"ann"}, "scope": {"z"}}))
	assert.Len(t, got(domain.Filter{}), 5, "an empty filter is no filter")
	assert.Len(t, got(nil), 5)
	assert.Empty(t, got(domain.Filter{"scope": {}}), "a key with no allowed value matches nothing")
	assert.Equal(t, 2, count(t, r, n, domain.Filter{"scope": {"x"}}))
	assert.Equal(t, 5, count(t, r, n, nil))

	// a filter narrows before the page is cut: a page of 1 from the filtered set
	assert.Len(t, got(domain.Filter{"scope": {"z"}}), 1)
	assert.Equal(t, []string{"z1"}, ids(search(t, r, query(c, n, domain.Filter{"scope": {"z"}}, 1))))
}

func resultShape(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	n := ns(t, "notes")
	given := map[string]bool{}
	var docs []domain.Doc
	for i := 0; i < 8; i++ {
		id := string(rune('a'+i)) + "-doc"
		given[id] = true
		docs = append(docs, doc(c, id, []float32{1, float32(i) / 10, 0.05}, nil))
	}
	upsert(t, r, n, docs...)
	ms := search(t, r, query(c, n, nil, 20))
	require.Len(t, ms, 8)
	seen := map[string]bool{}
	for i, m := range ms {
		assert.True(t, given[m.ID], "%s was never upserted", m.ID)
		assert.False(t, seen[m.ID], "%s twice", m.ID)
		seen[m.ID] = true
		assert.Equal(t, i+1, m.Rank)
		assert.False(t, math.IsNaN(m.Score))
		if i > 0 {
			assert.LessOrEqual(t, m.Score, ms[i-1].Score, "best first")
			if m.Score == ms[i-1].Score {
				assert.Less(t, ms[i-1].ID, m.ID, "ties by ID")
			}
		}
	}
	assert.Equal(t, ms, search(t, r, query(c, n, nil, 20)), "the same query, the same answer")
}

func kBound(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	n := ns(t, "notes")
	var docs []domain.Doc
	for i := 0; i < 15; i++ {
		docs = append(docs, doc(c, string(rune('a'+i)), []float32{1, float32(i) / 20, 0}, nil))
	}
	upsert(t, r, n, docs...)
	all := search(t, r, query(c, n, nil, 15))
	require.Len(t, all, 15)
	for _, k := range []int{1, 3, 14} {
		assert.Equal(t, ids(all)[:k], ids(search(t, r, query(c, n, nil, k))), "k=%d is the head", k)
	}
	assert.Len(t, search(t, r, query(c, n, nil, 0)), domain.DefaultRetrieveK, "k 0 is the default")
	assert.Len(t, search(t, r, query(c, n, nil, domain.MaxRetrieveK)), 15)
	_, err := r.Search(ctx, query(c, n, nil, domain.MaxRetrieveK+1))
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	_, err = r.Search(ctx, query(c, n, nil, -1))
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
}

func vectorOrder(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	if !c.Vector || !c.VectorIn {
		t.Skip("the backend does not search by vector a module gives it")
	}
	n := ns(t, "notes")
	d := func(id string, v []float32) domain.Doc { x := doc(c, id, v, nil); return x }
	upsert(t, r, n, d("same", []float32{1, 0, 0}), d("near", []float32{1, 1, 0}), d("far", []float32{0, 0, 1}), d("opposite", []float32{-1, 0, 0}), d("scaled", []float32{5, 0, 0}))
	q := domain.Query{Namespace: n, Mode: domain.ModeVector, Vector: []float32{1, 0, 0}, K: 10}
	ms := search(t, r, q)
	require.Len(t, ms, 5)
	assert.Equal(t, []string{"same", "scaled", "near", "far", "opposite"}, ids(ms), "by cosine: the length of a vector is not its meaning")
	assert.InDelta(t, 1.0, ms[0].Score, 1e-6)
	assert.InDelta(t, math.Sqrt2/2, ms[2].Score, 1e-6)
	assert.InDelta(t, -1.0, ms[4].Score, 1e-6)

	// a query of another dimension is refused, not compared
	q.Vector = []float32{1, 0}
	_, err := r.Search(ctx, q)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
}

func lexicalMode(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	if !c.Lexical || !c.TextIn {
		t.Skip("the backend does not search words a module gives it")
	}
	n := ns(t, "notes")
	put := func(id, text string) {
		d := doc(c, id, []float32{1, 0.1, 0}, nil)
		d.Text = text
		upsert(t, r, n, d)
	}
	put("cat", "the cat sat on the warm mat")
	put("dog", "the dog chased the ball")
	put("both", "a cat and a dog sat together")
	ms := search(t, r, domain.Query{Namespace: n, Mode: domain.ModeLexical, Text: "cat", K: 10})
	assert.ElementsMatch(t, []string{"cat", "both"}, ids(ms), "a document with no word of the query is not returned")
	ms = search(t, r, domain.Query{Namespace: n, Mode: domain.ModeLexical, Text: "cat dog", K: 10})
	assert.Equal(t, "both", ms[0].ID, "the document with both words ranks first")
	assert.Empty(t, search(t, r, domain.Query{Namespace: n, Mode: domain.ModeLexical, Text: "giraffe", K: 10}))
}

func hybridMode(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	if !c.Hybrid || !c.TextIn || !c.VectorIn {
		t.Skip("the backend does not answer a hybrid query")
	}
	n := ns(t, "notes")
	put := func(id, text string, v []float32) {
		d := doc(c, id, v, nil)
		d.Text = text
		upsert(t, r, n, d)
	}
	put("by-words", "the harbour pilot boards the ship", []float32{0, 0, 1})
	put("by-meaning", "a sailor climbs aboard the vessel", []float32{1, 0, 0})
	put("neither", "quarterly tax filing deadline", []float32{0, 1, 0})
	q := domain.Query{Namespace: n, Mode: domain.ModeHybrid, Text: "pilot", Vector: []float32{1, 0, 0}, K: 10}
	got := ids(search(t, r, q))
	require.GreaterOrEqual(t, len(got), 2)
	assert.ElementsMatch(t, []string{"by-words", "by-meaning"}, got[:2], "each list's best is in the fused head")
	assert.Equal(t, "neither", got[len(got)-1], "what neither list likes is last, if it is there at all")
}

func deletes(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	n, other := ns(t, "notes"), ns(t, "docs")
	upsert(t, r, n,
		doc(c, "a", []float32{1, 0.1, 0}, map[string]string{"source": "s1"}),
		doc(c, "b", []float32{1, 0.2, 0}, map[string]string{"source": "s1"}),
		doc(c, "c", []float32{1, 0.3, 0}, map[string]string{"source": "s2"}),
		doc(c, "d", []float32{1, 0.4, 0}, map[string]string{"source": "s3"}))
	upsert(t, r, other, doc(c, "a", []float32{1, 0.5, 0}, nil))

	del := func(sel domain.Selector) int {
		t.Helper()
		k, err := r.Delete(ctx, n, sel)
		require.NoError(t, err)
		return k
	}
	assert.Equal(t, 1, del(domain.Selector{IDs: []string{"d", "never-there"}}), "what is not there is not counted and is no error")
	assert.ElementsMatch(t, []string{"a", "b", "c"}, ids(search(t, r, query(c, n, nil, 10))))
	assert.Equal(t, 0, del(domain.Selector{IDs: []string{"d"}}), "a delete twice is a delete once")

	if c.Filter {
		assert.Equal(t, 2, del(domain.Selector{Filter: domain.Filter{"source": {"s1"}}}), "a delete by source")
		assert.Equal(t, []string{"c"}, ids(search(t, r, query(c, n, nil, 10))), "nothing of the source stays searchable")
		assert.Equal(t, 0, count(t, r, n, domain.Filter{"source": {"s1"}}))
		assert.Equal(t, 0, del(domain.Selector{IDs: []string{"c"}, Filter: domain.Filter{"source": {"s1"}}}), "an ID and a filter are both required")
		assert.Equal(t, 1, count(t, r, n, nil))
		assert.Equal(t, 1, del(domain.Selector{IDs: []string{"c"}, Filter: domain.Filter{"source": {"s2"}}}))
		upsert(t, r, n, doc(c, "c", []float32{1, 0.3, 0}, map[string]string{"source": "s2"}))
	} else {
		assert.Equal(t, 2, del(domain.Selector{IDs: []string{"a", "b"}}))
	}

	assert.Equal(t, 1, del(domain.Selector{All: true}), "All empties the namespace")
	assert.Equal(t, 0, count(t, r, n, nil))
	assert.Empty(t, search(t, r, query(c, n, nil, 10)))
	assert.Equal(t, 1, count(t, r, other, nil), "and only the namespace")

	for name, sel := range map[string]domain.Selector{"nothing chosen": {}, "an empty list": {IDs: []string{}}, "an empty filter": {Filter: domain.Filter{}}} {
		_, err := r.Delete(ctx, other, sel)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%s: %v", name, err)
	}
	assert.Equal(t, 1, count(t, r, other, nil), "a selector that chooses nothing deletes nothing")

	// a document is gone for good: it can be written again
	upsert(t, r, n, doc(c, "a", []float32{1, 0.1, 0}, nil))
	assert.Equal(t, []string{"a"}, ids(search(t, r, query(c, n, nil, 10))))
}

func idempotent(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	n := ns(t, "notes")
	docs := []domain.Doc{doc(c, "a", []float32{1, 0.1, 0}, map[string]string{"scope": "x"}), doc(c, "b", []float32{1, 0.2, 0}, nil)}
	assert.Equal(t, 2, upsert(t, r, n, docs...))
	before := search(t, r, query(c, n, nil, 10))
	assert.Equal(t, 0, upsert(t, r, n, docs...), "the same ids and hashes write nothing")
	assert.Equal(t, 2, count(t, r, n, nil))
	assert.Equal(t, before, search(t, r, query(c, n, nil, 10)))
	assert.Equal(t, 1, upsert(t, r, n, docs[0], doc(c, "c", []float32{1, 0.3, 0}, nil)), "one new in a batch of two")

	// no hash is no claim to be unchanged
	d := doc(c, "nohash", []float32{1, 0.4, 0}, nil)
	d.Hash = ""
	assert.Equal(t, 1, upsert(t, r, n, d))
	assert.Equal(t, 1, upsert(t, r, n, d), "a document with no hash is written every time")
	assert.Equal(t, 4, count(t, r, n, nil))

	// the same batch in another namespace is not a repeat
	assert.Equal(t, 2, upsert(t, r, ns(t, "docs"), docs...))
	assert.Equal(t, 0, upsert(t, r, n), "an empty batch writes nothing")
}

func replaces(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	n := ns(t, "notes")
	first := doc(c, "a", []float32{0, 1, 0}, map[string]string{"scope": "old"})
	first.Hash = "v1"
	upsert(t, r, n, first, doc(c, "b", []float32{0, 0, 1}, nil))
	second := doc(c, "a", []float32{1, 0, 0}, map[string]string{"scope": "new"})
	second.Hash = "v2"
	assert.Equal(t, 1, upsert(t, r, n, second))
	assert.Equal(t, 2, count(t, r, n, nil), "a replace is not an add")
	if c.Filter {
		assert.Equal(t, 0, count(t, r, n, domain.Filter{"scope": {"old"}}), "the old meta is gone, not merged")
		assert.Equal(t, 1, count(t, r, n, domain.Filter{"scope": {"new"}}))
	}
	if c.Vector && c.VectorIn {
		ms := search(t, r, domain.Query{Namespace: n, Mode: domain.ModeVector, Vector: []float32{1, 0, 0}, K: 2})
		assert.Equal(t, "a", ms[0].ID, "it ranks by its new vector")
	}
}

func copies(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	if !c.VectorIn || !c.Vector {
		t.Skip("no vectors to share")
	}
	n := ns(t, "notes")
	v := []float32{1, 0, 0}
	meta := map[string]string{"scope": "x"}
	d := doc(c, "a", v, meta)
	upsert(t, r, n, d, doc(c, "b", []float32{0, 1, 0}, nil))
	v[0], v[1] = 0, 1 // the caller reuses its slice and its map
	meta["scope"] = "changed"
	ms := search(t, r, domain.Query{Namespace: n, Mode: domain.ModeVector, Vector: []float32{1, 0, 0}, K: 1})
	assert.Equal(t, "a", ms[0].ID, "the stored vector is the one given, not the caller's slice")
	if c.Filter {
		assert.Equal(t, 1, count(t, r, n, domain.Filter{"scope": {"x"}}))
	}
}

func badInput(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	n := ns(t, "notes")
	upsert(t, r, n, doc(c, "good", []float32{1, 0.1, 0}, nil))
	invalid := func(name string, err error) {
		t.Helper()
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%s: %v", name, err)
	}
	up := func(ns domain.Namespace, docs ...domain.Doc) error { _, err := r.Upsert(ctx, ns, docs); return err }

	invalid("an empty namespace", up("", doc(c, "x", []float32{1, 0, 0}, nil)))
	invalid("a namespace that is not one", up("just-a-word", doc(c, "x", []float32{1, 0, 0}, nil)))
	invalid("an empty ID", up(n, doc(c, "", []float32{1, 0, 0}, nil)))
	invalid("the same ID twice in a batch", up(n, doc(c, "dup", []float32{1, 0, 0}, nil), doc(c, "dup", []float32{1, 1, 0}, nil)))
	if c.VectorIn {
		invalid("a vector of another dimension than the namespace's", up(n, doc(c, "x", []float32{1, 0}, nil)))
		invalid("a NaN", up(n, doc(c, "x", []float32{1, float32(math.NaN()), 0}, nil)))
		invalid("an infinity", up(n, doc(c, "x", []float32{float32(math.Inf(1)), 0, 0}, nil)))
		invalid("a vector of zeros", up(n, doc(c, "x", []float32{0, 0, 0}, nil)))
		// one bad document in a batch writes none of it
		invalid("a batch with one bad", up(n, doc(c, "fine", []float32{1, 0.5, 0}, nil), doc(c, "bad", []float32{1, 0}, nil)))
	} else {
		invalid("a batch with one bad", up(n, doc(c, "fine", nil, nil), doc(c, "", nil, nil)))
	}
	assert.Equal(t, 1, count(t, r, n, nil), "a refused batch wrote nothing of itself")
	assert.Equal(t, []string{"good"}, ids(search(t, r, query(c, n, nil, 10))))

	q := query(c, n, nil, 5)
	for name, mut := range map[string]func(domain.Query) domain.Query{
		"an empty namespace":    func(q domain.Query) domain.Query { q.Namespace = ""; return q },
		"an unknown mode":       func(q domain.Query) domain.Query { q.Mode = "fuzzy"; return q },
		"no mode":               func(q domain.Query) domain.Query { q.Mode = ""; return q },
		"no text and no vector": func(q domain.Query) domain.Query { q.Text, q.Vector = "", nil; return q },
	} {
		_, err := r.Search(ctx, mut(q))
		invalid(name, err)
	}
	if !c.Hybrid {
		q.Mode = domain.ModeHybrid
		_, err := r.Search(ctx, q)
		invalid("a mode the backend does not answer", err)
	}
	if !c.Vector {
		q.Mode = domain.ModeVector
		_, err := r.Search(ctx, q)
		invalid("a mode the backend does not answer", err)
	}
	if !c.Lexical {
		q.Mode = domain.ModeLexical
		_, err := r.Search(ctx, q)
		invalid("a mode the backend does not answer", err)
	}
	_, err := r.Count(ctx, "", nil)
	invalid("count in no namespace", err)
	_, err = r.Delete(ctx, "", domain.Selector{All: true})
	invalid("delete in no namespace", err)
}

func doneContext(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	n := ns(t, "notes")
	upsert(t, r, n, doc(c, "a", []float32{1, 0, 0}, nil))
	done, cancel := context.WithCancel(context.Background())
	cancel()
	unavailable := func(name string, err error) {
		t.Helper()
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", name, err)
		assert.True(t, domain.IsRetryable(err), name)
	}
	_, err := r.Upsert(done, n, []domain.Doc{doc(c, "b", []float32{1, 1, 0}, nil)})
	unavailable("upsert", err)
	_, err = r.Delete(done, n, domain.Selector{All: true})
	unavailable("delete", err)
	_, err = r.Count(done, n, nil)
	unavailable("count", err)
	_, err = r.Search(done, query(c, n, nil, 5))
	unavailable("search", err)
	assert.Equal(t, 1, count(t, r, n, nil), "a refused call changed nothing")
}

func down(t *testing.T, h Harness) {
	if h.SetDown == nil {
		t.Skip("the backend has no way to be taken down")
	}
	r, c := h.Retriever, h.Retriever.Caps()
	n := ns(t, "notes")
	upsert(t, r, n, doc(c, "a", []float32{1, 0, 0}, nil))
	h.SetDown(true)
	unavailable := func(name string, err error) {
		t.Helper()
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", name, err)
		assert.True(t, domain.IsRetryable(err), name)
	}
	_, err := r.Upsert(ctx, n, []domain.Doc{doc(c, "b", []float32{1, 1, 0}, nil)})
	unavailable("upsert", err)
	_, err = r.Delete(ctx, n, domain.Selector{All: true})
	unavailable("delete", err)
	_, err = r.Count(ctx, n, nil)
	unavailable("count", err)
	_, err = r.Search(ctx, query(c, n, nil, 5))
	unavailable("search", err)
	h.SetDown(false)
	assert.Equal(t, 1, count(t, r, n, nil), "nothing changed while it was down, and it serves again")
	assert.Equal(t, []string{"a"}, ids(search(t, r, query(c, n, nil, 5))))
}

func failsFirst(t *testing.T, h Harness) {
	if h.FailNext == nil {
		t.Skip("the backend has no way to fail a call")
	}
	r, c := h.Retriever, h.Retriever.Caps()
	n := ns(t, "notes")
	h.FailNext(1)
	_, err := r.Upsert(ctx, n, []domain.Doc{doc(c, "a", []float32{1, 0, 0}, nil)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable))
	assert.Equal(t, 0, count(t, r, n, nil), "a call that failed first wrote nothing")
	assert.Equal(t, 1, upsert(t, r, n, doc(c, "a", []float32{1, 0, 0}, nil)), "the next call is served")
	h.FailNext(2)
	_, err = r.Search(ctx, query(c, n, nil, 5))
	require.Error(t, err)
	_, err = r.Count(ctx, n, nil)
	require.Error(t, err, "two calls were to fail")
	assert.Equal(t, 1, count(t, r, n, nil))
}

func replyLost(t *testing.T, h Harness) {
	if h.FailNextAfterApply == nil {
		t.Skip("the backend has no way to lose a reply")
	}
	r, c := h.Retriever, h.Retriever.Caps()
	n := ns(t, "notes")
	docs := []domain.Doc{doc(c, "a", []float32{1, 0, 0}, map[string]string{"source": "s"}), doc(c, "b", []float32{1, 1, 0}, map[string]string{"source": "s"})}
	h.FailNextAfterApply(1)
	_, err := r.Upsert(ctx, n, docs)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable))
	assert.True(t, domain.IsRetryable(err))
	// the caller cannot know; it retries, and the retry costs nothing
	w, err := r.Upsert(ctx, n, docs)
	require.NoError(t, err)
	assert.Equal(t, 0, w, "the first write had applied: the retry finds the same hashes")
	assert.Equal(t, 2, count(t, r, n, nil), "not four")

	h.FailNextAfterApply(1)
	_, err = r.Delete(ctx, n, domain.Selector{IDs: []string{"a"}})
	require.Error(t, err)
	k, err := r.Delete(ctx, n, domain.Selector{IDs: []string{"a"}})
	require.NoError(t, err, "a delete twice is a delete once")
	assert.Equal(t, 0, k)
	assert.Equal(t, 1, count(t, r, n, nil))
}

func concurrency(t *testing.T, h Harness) {
	r, c := h.Retriever, h.Retriever.Caps()
	n := ns(t, "notes")
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				id := string(rune('a'+w)) + string(rune('0'+i))
				_, err := r.Upsert(ctx, n, []domain.Doc{doc(c, id, []float32{1, float32(w) / 10, float32(i) / 10}, nil)})
				assert.NoError(t, err)
				_, err = r.Search(ctx, query(c, n, nil, 5))
				assert.NoError(t, err)
				_, err = r.Count(ctx, n, nil)
				assert.NoError(t, err)
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, 80, count(t, r, n, nil))
}
