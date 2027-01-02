package retrievertest

import (
	"context"
	"errors"
	"math"
	"slices"
	"sort"
	"sync"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/textindex"
	"github.com/loaapp/arbor/vecindex"
)

// Memory is the in-memory retriever (docs/2026-12-26-design-embeddings.md §12.1):
// documents in maps, vectors in a vecindex.Matrix per namespace scanned
// exactly, words scored by BM25 over textindex's tokens, a hybrid query fused
// by reciprocal rank. It answers every mode, honours a filter and is searched
// by the node ("node" encryption). It models what a real backend does to its
// caller: a down backend (SetDown), the next calls failing with no effect
// (FailNext), a write applied with its reply lost (FailNextAfterApply), a done
// context refused as unavailable.
type Memory struct {
	mu        sync.Mutex
	spaces    map[domain.Namespace]*space
	down      bool
	failing   int
	lostReply int
	calls     int
}

type space struct {
	docs map[string]*entry
	mat  *vecindex.Matrix // the rows that have a vector; nil until the first
}

type entry struct {
	doc    domain.Doc // a copy, whose Vector is not kept (the matrix holds its direction)
	terms  map[string]int
	length int
}

var _ domain.Retriever = (*Memory)(nil)

// NewMemory is an empty in-memory retriever.
func NewMemory() *Memory { return &Memory{spaces: map[domain.Namespace]*space{}} }

// SetDown makes every call answer unavailable until it is set false.
func (m *Memory) SetDown(down bool) { m.mu.Lock(); m.down = down; m.mu.Unlock() }

// FailNext makes the next n calls answer unavailable, with no effect.
func (m *Memory) FailNext(n int) { m.mu.Lock(); m.failing = n; m.mu.Unlock() }

// FailNextAfterApply makes the next n writes (upsert, delete) take effect and
// then answer unavailable: the reply was lost, and the caller retries.
func (m *Memory) FailNextAfterApply(n int) { m.mu.Lock(); m.lostReply = n; m.mu.Unlock() }

// Calls is the number of calls the retriever has had, refused ones included.
func (m *Memory) Calls() int { m.mu.Lock(); defer m.mu.Unlock(); return m.calls }

// Caps implements domain.Retriever.
func (m *Memory) Caps() domain.RetrieverCaps {
	return domain.RetrieverCaps{Lexical: true, Vector: true, Hybrid: true, TextIn: true, VectorIn: true, Filter: true, Encryption: domain.EncryptionNode}
}

func unavailable(reason string, cause error) error { return domain.Unavailable(reason, cause) }

// begin counts a call and decides whether it is served; the caller holds no
// lock when it returns.
func (m *Memory) begin(ctx context.Context, write bool) (lose bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, unavailable("the retriever was not called: context done", err)
	}
	m.mu.Lock()
	m.calls++
	switch {
	case m.down:
		m.mu.Unlock()
		return false, unavailable("the retriever is unavailable", nil)
	case m.failing > 0:
		m.failing--
		m.mu.Unlock()
		return false, unavailable("the retriever is unavailable", nil)
	}
	if write && m.lostReply > 0 {
		m.lostReply--
		lose = true
	}
	return lose, nil // m.mu stays held: the call runs under it, and end releases it
}

// end releases what begin took and, for a write whose reply is lost, turns
// its result into the error the caller sees.
func (m *Memory) end(lose bool, err error) error {
	m.mu.Unlock()
	if err == nil && lose {
		return unavailable("the retriever's reply was lost", nil)
	}
	return err
}

func (m *Memory) space(ns domain.Namespace) *space {
	sp := m.spaces[ns]
	if sp == nil {
		sp = &space{docs: map[string]*entry{}}
		m.spaces[ns] = sp
	}
	return sp
}

func invalid(field, msg string) error {
	return domain.Invalid("retrieval: "+msg, domain.Detail{Field: field, Message: msg})
}

func checkNS(ns domain.Namespace) error {
	if !ns.Valid() {
		return invalid("namespace", "a namespace is <app>/<partition>/<kind>")
	}
	return nil
}

// Upsert implements domain.Retriever.
func (m *Memory) Upsert(ctx context.Context, ns domain.Namespace, docs []domain.Doc) (written int, err error) {
	lose, err := m.begin(ctx, true)
	if err != nil {
		return 0, err
	}
	defer func() { err = m.end(lose, err) }()
	if err := checkNS(ns); err != nil {
		return 0, err
	}
	sp := m.spaces[ns]
	dim := 0
	if sp != nil && sp.mat != nil && sp.mat.Len() > 0 {
		dim = sp.mat.Dim()
	}
	seen := map[string]bool{}
	for _, d := range docs { // the whole batch is checked before any of it is written
		if d.ID == "" {
			return 0, invalid("id", "a document needs an ID")
		}
		if seen[d.ID] {
			return 0, invalid("id", "the same ID twice in one batch: "+d.ID)
		}
		seen[d.ID] = true
		if len(d.Vector) > 0 {
			if _, err := vecindex.Normalize(d.Vector); err != nil {
				return 0, invalid("vector", err.Error())
			}
			if dim == 0 {
				dim = len(d.Vector)
			} else if len(d.Vector) != dim {
				return 0, invalid("vector", "a vector of another dimension than the namespace's")
			}
		}
	}
	sp = m.space(ns)
	for _, d := range docs {
		if old := sp.docs[d.ID]; old != nil && d.Hash != "" && old.doc.Hash == d.Hash {
			continue
		}
		if sp.mat != nil && sp.mat.Len() == 0 {
			sp.mat = nil // its last row went: the next vector may be of another dimension
		}
		if len(d.Vector) > 0 {
			if sp.mat == nil {
				sp.mat, _ = vecindex.NewMatrix(len(d.Vector))
			}
			if err := sp.mat.Set(d.ID, d.Vector); err != nil {
				return written, invalid("vector", err.Error())
			}
		} else if sp.mat != nil {
			sp.mat.Delete(d.ID)
		}
		e := &entry{doc: domain.Doc{ID: d.ID, Text: d.Text, Hash: d.Hash, Meta: cloneMeta(d.Meta)}, terms: map[string]int{}}
		for _, t := range textindex.Tokens(d.Text) {
			e.terms[t]++
			e.length++
		}
		sp.docs[d.ID] = e
		written++
	}
	return written, nil
}

func cloneMeta(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Delete implements domain.Retriever.
func (m *Memory) Delete(ctx context.Context, ns domain.Namespace, sel domain.Selector) (n int, err error) {
	lose, err := m.begin(ctx, true)
	if err != nil {
		return 0, err
	}
	defer func() { err = m.end(lose, err) }()
	if err := checkNS(ns); err != nil {
		return 0, err
	}
	if !sel.All && len(sel.IDs) == 0 && len(sel.Filter) == 0 {
		return 0, invalid("selector", "a delete must choose documents: IDs, a filter or All")
	}
	sp := m.spaces[ns]
	if sp == nil {
		return 0, nil
	}
	for id, e := range sp.docs {
		if !sel.All {
			if len(sel.IDs) > 0 && !slices.Contains(sel.IDs, id) {
				continue
			}
			if len(sel.Filter) > 0 && !sel.Filter.Matches(e.doc.Meta) {
				continue
			}
		}
		delete(sp.docs, id)
		if sp.mat != nil {
			sp.mat.Delete(id)
		}
		n++
	}
	return n, nil
}

// Count implements domain.Retriever.
func (m *Memory) Count(ctx context.Context, ns domain.Namespace, f domain.Filter) (n int, err error) {
	lose, err := m.begin(ctx, false)
	if err != nil {
		return 0, err
	}
	defer func() { err = m.end(lose, err) }()
	if err := checkNS(ns); err != nil {
		return 0, err
	}
	sp := m.spaces[ns]
	if sp == nil {
		return 0, nil
	}
	for _, e := range sp.docs {
		if f.Matches(e.doc.Meta) {
			n++
		}
	}
	return n, nil
}

// Search implements domain.Retriever.
func (m *Memory) Search(ctx context.Context, q domain.Query) (out []domain.Match, err error) {
	lose, err := m.begin(ctx, false)
	if err != nil {
		return nil, err
	}
	defer func() { err = m.end(lose, err) }()
	if err := checkNS(q.Namespace); err != nil {
		return nil, err
	}
	k := q.K
	switch {
	case k < 0 || k > domain.MaxRetrieveK:
		return nil, invalid("k", "k is 0 (the default) to 1000")
	case k == 0:
		k = domain.DefaultRetrieveK
	}
	switch q.Mode {
	case domain.ModeVector:
		if len(q.Vector) == 0 {
			return nil, invalid("vector", "a vector query needs a vector")
		}
	case domain.ModeLexical:
		if q.Text == "" {
			return nil, invalid("text", "a lexical query needs text")
		}
	case domain.ModeHybrid:
		if len(q.Vector) == 0 || q.Text == "" {
			return nil, invalid("mode", "a hybrid query needs text and a vector")
		}
	default:
		return nil, invalid("mode", "the mode is lexical, vector or hybrid")
	}
	if len(q.Vector) > 0 {
		if _, err := vecindex.Normalize(q.Vector); err != nil {
			return nil, invalid("vector", err.Error())
		}
	}
	sp := m.spaces[q.Namespace]
	if sp == nil {
		return []domain.Match{}, nil
	}
	pool := k
	if q.Mode == domain.ModeHybrid {
		pool = max(4*k, 50)
	}
	var vec, lex []domain.Match
	if q.Mode != domain.ModeLexical {
		if vec, err = sp.searchVector(q, pool); err != nil {
			return nil, err
		}
	}
	if q.Mode != domain.ModeVector {
		lex = sp.searchLexical(q, pool)
	}
	switch q.Mode {
	case domain.ModeVector:
		return rank(vec, k), nil
	case domain.ModeLexical:
		return rank(lex, k), nil
	}
	fused, err := domain.RRF{}.Fuse(ctx, []domain.RankedList{vec, lex}, nil, k)
	if err != nil {
		return nil, err
	}
	return fused, nil
}

func rank(ms []domain.Match, k int) []domain.Match {
	if len(ms) > k {
		ms = ms[:k]
	}
	out := make([]domain.Match, len(ms))
	for i, m := range ms {
		out[i] = domain.Match{ID: m.ID, Score: m.Score, Rank: i + 1}
	}
	return out
}

func (sp *space) searchVector(q domain.Query, k int) ([]domain.Match, error) {
	if sp.mat == nil || sp.mat.Len() == 0 {
		return nil, nil
	}
	allow := func(id string) bool { return q.Filter.Matches(sp.docs[id].doc.Meta) }
	ss, err := sp.mat.Search(q.Vector, k, allow)
	if err != nil {
		if errors.Is(err, vecindex.ErrDim) {
			return nil, invalid("vector", "a query vector of another dimension than the namespace's")
		}
		return nil, invalid("vector", err.Error())
	}
	out := make([]domain.Match, len(ss))
	for i, s := range ss {
		out[i] = domain.Match{ID: s.ID, Score: s.Score}
	}
	return out, nil
}

// BM25, k1 1.2 and b 0.75 as textindex's, over every document of the
// namespace that has text; the statistics are the namespace's, a filter
// narrows only what is returned.
func (sp *space) searchLexical(q domain.Query, k int) []domain.Match {
	const k1, b = 1.2, 0.75
	var query []string
	seen := map[string]bool{}
	for _, t := range textindex.Tokens(q.Text) {
		if !seen[t] {
			seen[t] = true
			query = append(query, t)
		}
	}
	df := map[string]int{}
	total, n := 0, 0
	for _, e := range sp.docs {
		if e.length == 0 {
			continue
		}
		n++
		total += e.length
		for t := range e.terms {
			df[t]++
		}
	}
	if n == 0 || len(query) == 0 {
		return nil
	}
	avg := float64(total) / float64(n)
	var out []domain.Match
	for id, e := range sp.docs {
		if e.length == 0 || !q.Filter.Matches(e.doc.Meta) {
			continue
		}
		score := 0.0
		for _, t := range query {
			tf := float64(e.terms[t])
			if tf == 0 {
				continue
			}
			idf := math.Log(1 + (float64(n)-float64(df[t])+0.5)/(float64(df[t])+0.5))
			score += idf * tf * (k1 + 1) / (tf + k1*(1-b+b*float64(e.length)/avg))
		}
		if score > 0 {
			out = append(out, domain.Match{ID: id, Score: score})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > k {
		out = out[:k]
	}
	return out
}
