package piitest

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// Pattern is one row of Memory's table: a kind, a Go regular expression
// and the safe term a match adds to a finding ("" for none).
type Pattern struct {
	Kind string
	Expr string
	Term string
}

// DefaultPatterns are what NewMemory flags with no table given: an email
// address and a US social security number's shape, no checksum.
func DefaultPatterns() []Pattern {
	return []Pattern{
		{Kind: "email", Expr: `[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`},
		{Kind: "ssn", Expr: `\b\d{3}-\d{2}-\d{4}\b`},
	}
}

// Memory is an in-memory domain.PIIDetector, a table of patterns with the
// failure modes an outside detector has: down, one call failing, a done
// context. It counts what it was asked and keeps what it was asked it
// by, never the text. Safe for concurrent use.
type Memory struct {
	pats []compiled

	mu      sync.Mutex
	down    bool
	failing int
	calls   int
	wheres  []string
}

type compiled struct {
	Pattern
	re *regexp.Regexp
}

var _ domain.PIIDetector = (*Memory)(nil)

// NewMemory is a detector over patterns (DefaultPatterns when none is
// given). A pattern that does not compile panics: it is a test's table.
func NewMemory(patterns ...Pattern) *Memory {
	if len(patterns) == 0 {
		patterns = DefaultPatterns()
	}
	m := &Memory{}
	for _, p := range patterns {
		m.pats = append(m.pats, compiled{Pattern: p, re: regexp.MustCompile(p.Expr)})
	}
	return m
}

// SetDown makes every call answer unavailable.pii_detector until it is set
// false.
func (m *Memory) SetDown(down bool) { m.mu.Lock(); m.down = down; m.mu.Unlock() }

// FailNext makes the next n calls answer unavailable.pii_detector.
func (m *Memory) FailNext(n int) { m.mu.Lock(); m.failing = n; m.mu.Unlock() }

// Calls is the number of calls the detector has had, failed ones included.
func (m *Memory) Calls() int { m.mu.Lock(); defer m.mu.Unlock(); return m.calls }

// Wheres are the classes the calls named, in order.
func (m *Memory) Wheres() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.wheres...)
}

// Detect implements domain.PIIDetector.
func (m *Memory) Detect(ctx context.Context, scope domain.ScopeKey, where, value string) (domain.PIIFinding, error) {
	if err := ctx.Err(); err != nil {
		return domain.PIIFinding{}, domain.Unavailable("the PII detector was not called: context done", err)
	}
	m.mu.Lock()
	m.calls++
	m.wheres = append(m.wheres, where)
	fail := m.down || m.failing > 0
	if m.failing > 0 {
		m.failing--
	}
	m.mu.Unlock()
	if fail {
		return domain.PIIFinding{}, domain.New(domain.CodePIIDetectorUnavailable, "the PII detector is unavailable").WithRetryable(true)
	}
	type hit struct {
		domain.PIISpan
		term string
	}
	var hits []hit
	for _, p := range m.pats {
		for _, ix := range p.re.FindAllStringIndex(value, -1) {
			hits = append(hits, hit{domain.PIISpan{Kind: p.Kind, Start: ix[0], End: ix[1]}, p.Term})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Start < hits[j].Start })
	f := domain.PIIFinding{Redacted: value}
	var b strings.Builder
	last, terms := 0, map[string]bool{}
	for _, h := range hits {
		if h.Start < last {
			continue // overlaps one already taken
		}
		f.Spans = append(f.Spans, h.PIISpan)
		b.WriteString(value[last:h.Start])
		b.WriteString("[" + strings.ToUpper(h.Kind) + "]")
		last = h.End
		if h.term != "" {
			terms[h.term] = true
		}
	}
	if len(f.Spans) == 0 {
		return f, nil
	}
	b.WriteString(value[last:])
	f.Flagged, f.Redacted = true, b.String()
	for t := range terms {
		f.Terms = append(f.Terms, t)
	}
	sort.Strings(f.Terms)
	return f, nil
}
