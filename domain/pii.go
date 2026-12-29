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
// What a finding does here: a control field a detector flags is refused
// (CheckNoPII, req.invalid.pii), naming the field, the kinds and their
// counts and never the text. The brief's other consequence, a flagged value
// sealed and found by its keyed digest, is not built (the brief's "Built"
// note says why). The detector never sends a value off the node unless the
// embedder's own implementation does: the one that ships (content/pii) is
// patterns and checksums in process.

// Codes of the detector seam.
const (
	// CodePIIFound refuses a control field that holds personal data.
	CodePIIFound = "req.invalid.pii"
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

// PIIValue is one control field's value to check: Field is its name as a
// caller says it (an error detail's field), Where its class.
type PIIValue struct {
	Field string
	Where string
	Value string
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

// CheckNoPII runs det over the values and refuses the call when one holds
// personal data (req.invalid.pii, one detail per field: its kinds and
// counts, never the text), or when the detector could not answer
// (unavailable.pii_detector, retryable). With no detector, or the default,
// it does nothing. What it found is in no log and no span: the error is all
// there is, and it holds the kinds and counts alone.
func CheckNoPII(ctx context.Context, det PIIDetector, scope ScopeKey, values ...PIIValue) error {
	if IsNoPII(det) {
		return nil
	}
	if err := scope.Check("scope"); err != nil {
		return err
	}
	var found []Detail
	for _, v := range values {
		if v.Value == "" {
			continue
		}
		f, err := det.Detect(ctx, scope, v.Where, v.Value)
		if err != nil {
			if HasCode(err, CodePIIDetectorUnavailable) {
				return err
			}
			// the embedder's own error: its words may hold the value or an
			// address, so only the code crosses
			return New(CodePIIDetectorUnavailable, "the PII detector could not check "+v.Field+"; try again").WithCause(err).WithRetryable(true)
		}
		if f.Flagged {
			found = append(found, FieldDetail(v.Field, "pii", "holds personal data ("+PIISummary(f.Spans)+")"))
		}
	}
	if len(found) == 0 {
		return nil
	}
	fields := make([]string, len(found))
	for i, d := range found {
		fields[i] = d.Field
	}
	return New(CodePIIFound, "a control field holds personal data ("+strings.Join(fields, ", ")+"): external ids, labels, instance keys and note keys are stored in clear; put personal data in a body, which is sealed").
		WithDetails(found...).WithRetryable(false)
}
