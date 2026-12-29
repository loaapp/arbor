package domain_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/piitest"
)

func TestNoPIIFlagsNothingAndHandsTheValueBack(t *testing.T) {
	f, err := domain.NoPII{}.Detect(context.Background(), domain.AppScope("care"), domain.PIIWhereExternalID, "ann@example.com")
	require.NoError(t, err)
	assert.False(t, f.Flagged)
	assert.Equal(t, "ann@example.com", f.Redacted)
	assert.Empty(t, f.Spans)
	assert.True(t, domain.IsNoPII(nil), "no detector is the default")
	assert.True(t, domain.IsNoPII(domain.NoPII{}))
	assert.False(t, domain.IsNoPII(piitest.NewMemory()))
}

func TestNoPIIRefusesADoneContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := domain.NoPII{}.Detect(ctx, domain.AppScope("care"), domain.PIIWhereExternalID, "x")
	assert.True(t, domain.HasCode(err, "unavailable"))
}

func guardOf(det domain.PIIDetector) domain.PIIGuard {
	return domain.PIIGuard{Detector: det, Digest: domain.PlainDigester{}}
}

func TestPIIGuardAsksNoOneForTheDefaultOrAnEmptyValue(t *testing.T) {
	ctx := context.Background()
	m := piitest.NewMemory()
	for _, g := range []domain.PIIGuard{{}, guardOf(nil), guardOf(domain.NoPII{}), {Detector: m}} {
		assert.False(t, g.Active())
		flagged, err := g.Flagged(ctx, "care", domain.PIIWhereExternalID, "external_id", "ann@example.com")
		require.NoError(t, err)
		assert.False(t, flagged)
	}
	g := guardOf(m)
	assert.True(t, g.Active())
	flagged, err := g.Flagged(ctx, "care", domain.PIIWhereExternalID, "external_id", "")
	require.NoError(t, err)
	assert.False(t, flagged)
	assert.Equal(t, 0, m.Calls(), "nothing reached the detector")
}

func TestPIIGuardFlagsAValueAndNamesItByItsDigestForm(t *testing.T) {
	ctx := context.Background()
	g := guardOf(piitest.NewMemory())
	flagged, err := g.Flagged(ctx, "care", domain.PIIWhereLabel, "labels.owner", "ann@example.com")
	require.NoError(t, err)
	assert.True(t, flagged)
	clean, err := g.Flagged(ctx, "care", domain.PIIWhereLabel, "labels.owner", "order-1042")
	require.NoError(t, err)
	assert.False(t, clean)
	form, err := g.Form(ctx, "care", "ann@example.com")
	require.NoError(t, err)
	assert.True(t, domain.IsPIIForm(form))
	assert.NotContains(t, form, "ann")
	again, _ := g.Form(ctx, "care", "ann@example.com")
	assert.Equal(t, form, again, "the form is deterministic")
	other, _ := g.Form(ctx, "care", "bob@example.com")
	assert.NotEqual(t, form, other)
}

func TestPIIGuardRefusesAValueSpelledAsADigestFormWhenItIsNotFlagged(t *testing.T) {
	_, err := guardOf(piitest.NewMemory()).Flagged(context.Background(), "care", domain.PIIWhereExternalID, "external_id", domain.PIIFormPrefix+"abc")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePIIForm))
	assert.False(t, domain.IsRetryable(err))
}

func TestPIIGuardWithTheDetectorDownFailsRetryablyAndNeverPasses(t *testing.T) {
	m := piitest.NewMemory()
	m.SetDown(true)
	_, err := guardOf(m).Flagged(context.Background(), "care", domain.PIIWhereExternalID, "external_id", "order-1042")
	require.Error(t, err, "an unchecked value is not a clean one")
	assert.True(t, domain.HasCode(err, domain.CodePIIDetectorUnavailable))
	assert.True(t, domain.IsRetryable(err))
}

type brokenDetector struct{}

func (brokenDetector) Detect(context.Context, domain.ScopeKey, string, string) (domain.PIIFinding, error) {
	return domain.PIIFinding{}, errors.New("connection reset by peer at 10.0.0.7")
}

func TestPIIGuardMakesAnEmbeddersPlainErrorRetryableAndKeepsItsCauseOutOfTheReason(t *testing.T) {
	_, err := guardOf(brokenDetector{}).Flagged(context.Background(), "care", domain.PIIWhereExternalID, "external_id", "ann@example.com")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePIIDetectorUnavailable))
	assert.True(t, domain.IsRetryable(err))
	de := domain.As(err)
	require.NotNil(t, de)
	assert.False(t, strings.Contains(de.Reason, "ann@example.com"), "the value is never in a reason")
}

func TestPIIKindsSummaryCountsEachKind(t *testing.T) {
	got := domain.PIISummary([]domain.PIISpan{{Kind: "email"}, {Kind: "card"}, {Kind: "email"}})
	assert.Equal(t, "card 1, email 2", got)
	assert.Equal(t, "personal data", domain.PIISummary(nil))
}
