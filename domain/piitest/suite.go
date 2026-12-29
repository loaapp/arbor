// Package piitest is the contract suite of the PII detector seam
// (docs/2026-12-26-design-content-encryption.md §14A): Run holds every
// domain.PIIDetector to the same behaviour, and Memory is an in-memory
// detector standing in for an outside one, with the failure modes a real
// one has (the way ciphertest.Fake stands in for a KMS).
package piitest

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Harness is what an implementation hands the suite.
type Harness struct {
	// Detector is the detector under test.
	Detector domain.PIIDetector
	// Flagged are values the detector must flag, each holding personal data
	// of the kind named. Empty: the detector flags nothing (domain.NoPII)
	// and the groups about a finding are skipped.
	Flagged []Sample
	// Clean are values the detector must not flag.
	Clean []string
	// SetDown makes the detector refuse every call (true) or serve again;
	// nil skips the failure group.
	SetDown func(down bool)
}

// Sample is a value holding personal data and what it holds.
type Sample struct {
	Value string
	Kind  string
}

// Scope is the scope the suite detects under.
var scope = domain.AppScope("care")

// Run holds an implementation to the contract: each group is a test of its
// own that fails alone and says what to fix. open returns a fresh harness.
func Run(t *testing.T, open func(t *testing.T) Harness) {
	t.Helper()
	groups := []struct {
		name    string
		finding bool
		fn      func(*testing.T, Harness)
	}{
		{"FlaggedValueHasAFinding", true, flaggedFinding},
		{"TermsHoldNoneOfTheFlaggedText", true, termsAreSafe},
		{"RedactedHoldsNoneOfTheFlaggedTextAndIsStable", true, redactedIsStable},
		{"SpansAreWithinTheValueAndCarryNoText", true, spansAreWithin},
		{"CleanValueComesBackUnchanged", false, cleanUnchanged},
		{"SameValueSameFinding", false, deterministic},
		{"DoneContextIsUnavailable", false, doneContext},
		{"DownDetectorFailsAndNeverAnswersClean", false, downFails},
		{"Concurrency", false, concurrency},
	}
	for _, g := range groups {
		t.Run(g.name, func(t *testing.T) {
			h := open(t)
			require.NotNil(t, h.Detector, "the harness has a detector")
			if g.finding && len(h.Flagged) == 0 {
				t.Skip("the detector flags nothing: no finding to hold it to")
			}
			if g.name == "DownDetectorFailsAndNeverAnswersClean" && h.SetDown == nil {
				t.Skip("the detector has no way to be taken down")
			}
			g.fn(t, h)
		})
	}
}

func detect(t *testing.T, h Harness, where, v string) domain.PIIFinding {
	t.Helper()
	f, err := h.Detector.Detect(context.Background(), scope, where, v)
	require.NoError(t, err)
	return f
}

func flaggedFinding(t *testing.T, h Harness) {
	for _, s := range h.Flagged {
		f := detect(t, h, domain.PIIWhereExternalID, s.Value)
		assert.True(t, f.Flagged, "%q holds %s", s.Value, s.Kind)
		kinds := map[string]bool{}
		for _, sp := range f.Spans {
			kinds[sp.Kind] = true
		}
		assert.True(t, kinds[s.Kind], "the finding names %s, got %v", s.Kind, f.Spans)
	}
}

func spanTexts(v string, f domain.PIIFinding) []string {
	var out []string
	for _, sp := range f.Spans {
		out = append(out, v[sp.Start:sp.End])
	}
	return out
}

func termsAreSafe(t *testing.T, h Harness) {
	for _, s := range h.Flagged {
		f := detect(t, h, domain.PIIWhereLabel, s.Value)
		for _, term := range f.Terms {
			require.NotEmpty(t, term)
			for _, text := range spanTexts(s.Value, f) {
				assert.NotContains(t, term, text, "a term holds none of the flagged text")
			}
		}
	}
}

func redactedIsStable(t *testing.T, h Harness) {
	for _, s := range h.Flagged {
		f := detect(t, h, domain.PIIWhereNoteKey, s.Value)
		assert.NotEqual(t, s.Value, f.Redacted)
		for _, text := range spanTexts(s.Value, f) {
			assert.NotContains(t, f.Redacted, text, "each span is replaced by a typed marker")
		}
		again := detect(t, h, domain.PIIWhereNoteKey, f.Redacted)
		assert.False(t, again.Flagged, "redacting the redaction finds nothing: %q", f.Redacted)
		assert.Equal(t, f.Redacted, again.Redacted, "and changes nothing")
	}
}

func spansAreWithin(t *testing.T, h Harness) {
	for _, s := range h.Flagged {
		f := detect(t, h, domain.PIIWhereLabel, s.Value)
		last := 0
		for _, sp := range f.Spans {
			require.NotEmpty(t, sp.Kind)
			require.GreaterOrEqual(t, sp.Start, last, "spans are in order and apart")
			require.Less(t, sp.Start, sp.End)
			require.LessOrEqual(t, sp.End, len(s.Value))
			last = sp.End
		}
	}
}

func cleanUnchanged(t *testing.T, h Harness) {
	for _, v := range h.Clean {
		f := detect(t, h, domain.PIIWhereExternalID, v)
		assert.False(t, f.Flagged, "%q", v)
		assert.Equal(t, v, f.Redacted)
		assert.Empty(t, f.Spans)
		assert.Empty(t, f.Terms)
	}
}

func deterministic(t *testing.T, h Harness) {
	vs := append([]string(nil), h.Clean...)
	for _, s := range h.Flagged {
		vs = append(vs, s.Value)
	}
	for _, v := range vs {
		a, b := detect(t, h, domain.PIIWhereLabel, v), detect(t, h, domain.PIIWhereLabel, v)
		assert.Equal(t, a, b, "%q", v)
	}
}

func doneContext(t *testing.T, h Harness) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := h.Detector.Detect(ctx, scope, domain.PIIWhereLabel, "x")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "a done context is unavailable, never a clean answer: %v", err)
}

func downFails(t *testing.T, h Harness) {
	h.SetDown(true)
	vs := append([]string(nil), h.Clean...)
	for _, s := range h.Flagged {
		vs = append(vs, s.Value)
	}
	for _, v := range vs {
		f, err := h.Detector.Detect(context.Background(), scope, domain.PIIWhereLabel, v)
		require.Error(t, err, "a detector that is down fails; it never answers clean")
		assert.True(t, domain.HasCode(err, domain.CodePIIDetectorUnavailable), "%v", err)
		assert.True(t, domain.IsRetryable(err))
		if v != "" {
			assert.False(t, strings.Contains(err.Error(), v), "the value is never in the error")
		}
		assert.Equal(t, domain.PIIFinding{}, f)
	}
	h.SetDown(false)
	_, err := h.Detector.Detect(context.Background(), scope, domain.PIIWhereLabel, "x")
	assert.NoError(t, err, "and serves again")
}

func concurrency(t *testing.T, h Harness) {
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, s := range h.Flagged {
				_, err := h.Detector.Detect(context.Background(), scope, domain.PIIWhereLabel, s.Value)
				assert.NoError(t, err)
			}
			for _, v := range h.Clean {
				_, err := h.Detector.Detect(context.Background(), scope, domain.PIIWhereLabel, v)
				assert.NoError(t, err)
			}
		}()
	}
	wg.Wait()
}
