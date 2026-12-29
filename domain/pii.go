package domain

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// The PII detector seam (docs/2026-12-26-design-content-encryption.md §14A,
// owner D5, wave C11): an interface an embedder replaces, that classifies a
// value at write. It runs only on the fields the content policy marks
// `detect` (a control field: an external id, a label, an instance key, a
// memory note's key) and on what a search index is built from, never on a
// body (those are sealed already).
//
// What a finding does (owner D5): a control field a detector flags is stored
// sealed and found by the keyed digest of its text (PIIGuard): the column that
// is the field's key (external_id, a label's value, instance_key, a note's
// key) holds the digest form (PIIForm) in place of the text, so the unique
// indexes, equality filters and joins keep working on it, and the sealed text
// sits beside it for the readers allowed to see it. A value that is not
// flagged stays clear. The detector never sends a value off the node unless
// the embedder's own implementation does: the one that ships (content/pii) is
// patterns and checksums in process.

// Codes of the detector seam.
const (
	// CodePIIForm refuses a control field, not flagged, whose text begins
	// with PIIFormPrefix: that spelling is the digest form's alone.
	CodePIIForm = "req.invalid.pii_form"
	// CodePIIDetectorUnavailable is a detector that could not answer (down,
	// timed out, a done context): retryable. A value is never written
	// because the detector was away.
	CodePIIDetectorUnavailable = "unavailable.pii_detector"
)

// Where a value is detected, the class a detector may treat differently.
const (
	PIIWhereExternalID  = "kernel.external_id"
	PIIWhereLabel       = "kernel.label"
	PIIWhereInstanceKey = "kernel.instance_key"
	PIIWhereNoteKey     = "memory.note_key"
	PIIWhereSearchIndex = "search.index"
)

// PIISpan is one thing a detector found: its kind ("email", "card",
// "phone", ...) and where it sits in the value, as byte offsets. A span
// carries no text.
type PIISpan struct {
	Kind       string
	Start, End int
}

// PIIFinding is a detector's answer for one value.
type PIIFinding struct {
	// Flagged says the value holds personal data.
	Flagged bool
	// Terms are safe terms a flagged value may be matched on (a domain, a
	// last four, a bucketed age): never the personal data itself.
	Terms []string
	// Redacted is the value with each span replaced by a typed marker
	// ([EMAIL], [PHONE]); equal to the value when nothing was found. A
	// search index is built from it.
	Redacted string
	// Spans are what was found, in order and apart.
	Spans []PIISpan
}

// PIIDetector classifies one value at write. where names the field's class
// (the PIIWhere constants); scope is the app or partition the value belongs
// to. An answer is for the value alone and the same value gets the same
// answer. A detector that cannot answer returns an error and a zero finding
// (CodePIIDetectorUnavailable, retryable), never "not flagged".
type PIIDetector interface {
	Detect(ctx context.Context, scope ScopeKey, where string, value string) (PIIFinding, error)
}

// NoPII is the built-in default: it flags nothing and costs nothing, so a
// node with no detector behaves as the brief's §1 says.
type NoPII struct{}

var _ PIIDetector = NoPII{}

// Detect implements PIIDetector.
func (NoPII) Detect(ctx context.Context, _ ScopeKey, _ string, value string) (PIIFinding, error) {
	if err := ctx.Err(); err != nil {
		return PIIFinding{}, Unavailable("the PII detector was not called: context done", err)
	}
	return PIIFinding{Redacted: value}, nil
}

// IsNoPII reports whether d is the default (nil or NoPII): a caller skips
// the check altogether.
func IsNoPII(d PIIDetector) bool {
	if d == nil {
		return true
	}
	_, ok := d.(NoPII)
	return ok
}

// PIIFormPrefix begins the digest form of a flagged control field.
const PIIFormPrefix = "pii1."

// PIIForm is the digest form a flagged control field is stored as: the
// prefix and the keyed digest (Digester) of its text under the app's scope.
func PIIForm(digest string) string { return PIIFormPrefix + digest }

// IsPIIForm reports whether s is spelled as a digest form.
func IsPIIForm(s string) bool { return strings.HasPrefix(s, PIIFormPrefix) }

// PIIGuard is a PII detector with the Digester that names what it flags: how
// a sealing store decides, for one control field, whether to keep it clear
// or as its digest form. The zero value is inactive.
type PIIGuard struct {
	Detector PIIDetector
	Digest   Digester
}

// Active says the guard has a detector other than the default; an inactive
// guard changes nothing.
func (g PIIGuard) Active() bool { return !IsNoPII(g.Detector) && g.Digest != nil }

// Flagged asks the detector about one control field's value under the app's
// scope. A detector that cannot answer is unavailable.pii_detector
// (retryable; an embedder's plain error crosses by its code alone, its words
// kept out), so the field is never written clear because the detector was
// away; a value that is not flagged yet is spelled as a digest form is
// refused (req.invalid.pii_form). Never logged: only the answer returns.
func (g PIIGuard) Flagged(ctx context.Context, app, where, field, value string) (bool, error) {
	if !g.Active() || value == "" {
		return false, nil
	}
	f, err := g.Detector.Detect(ctx, AppScope(app), where, value)
	if err != nil {
		if HasCode(err, CodePIIDetectorUnavailable) {
			return false, err
		}
		return false, New(CodePIIDetectorUnavailable, "the PII detector could not check "+field+"; try again").WithCause(err).WithRetryable(true)
	}
	if !f.Flagged && IsPIIForm(value) {
		return false, New(CodePIIForm, "a control field may not begin with "+PIIFormPrefix).WithDetails(FieldDetail(field, "reserved", "that spelling is the form the node stores a flagged value as"))
	}
	return f.Flagged, nil
}

// Form is value's digest form under the app's scope.
func (g PIIGuard) Form(ctx context.Context, app, value string) (string, error) {
	d, err := g.Digest.Digest(ctx, AppScope(app), []byte(value))
	if err != nil {
		return "", err
	}
	return PIIForm(d), nil
}

// PIISummary says what spans hold, by kind and count in kind order
// ("card 1, email 2"), never the text; "personal data" for none.
func PIISummary(spans []PIISpan) string {
	if len(spans) == 0 {
		return "personal data"
	}
	count := map[string]int{}
	for _, s := range spans {
		count[s.Kind]++
	}
	kinds := make([]string, 0, len(count))
	for k := range count {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	parts := make([]string, len(kinds))
	for i, k := range kinds {
		parts[i] = fmt.Sprintf("%s %d", k, count[k])
	}
	return strings.Join(parts, ", ")
}
