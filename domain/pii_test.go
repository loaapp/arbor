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

func TestCheckNoPIIPassesCleanValuesAndSkipsTheDefault(t *testing.T) {
	ctx := context.Background()
	m := piitest.NewMemory()
	require.NoError(t, domain.CheckNoPII(ctx, m, domain.AppScope("care"),
		domain.PIIValue{Field: "external_id", Where: domain.PIIWhereExternalID, Value: "order-1042"}))
	// the default never calls out: not even for a value it would flag
	require.NoError(t, domain.CheckNoPII(ctx, nil, domain.AppScope("care"),
		domain.PIIValue{Field: "external_id", Where: domain.PIIWhereExternalID, Value: "ann@example.com"}))
	require.NoError(t, domain.CheckNoPII(ctx, domain.NoPII{}, domain.AppScope("care"),
		domain.PIIValue{Field: "external_id", Where: domain.PIIWhereExternalID, Value: "ann@example.com"}))
	assert.Equal(t, 1, m.Calls(), "only the first check reached the detector: the default never calls out")
}

func TestCheckNoPIIRefusesAFlaggedValueNamingKindsAndCountsNeverTheText(t *testing.T) {
	ctx := context.Background()
	const secret = "ann@example.com"
	err := domain.CheckNoPII(ctx, piitest.NewMemory(), domain.AppScope("care"),
		domain.PIIValue{Field: "labels.owner", Where: domain.PIIWhereLabel, Value: "mail " + secret + " or bob@example.org"},
		domain.PIIValue{Field: "external_id", Where: domain.PIIWhereExternalID, Value: "fine"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePIIFound), "%v", err)
	assert.False(t, domain.IsRetryable(err))
	de := domain.As(err)
	require.NotNil(t, de)
	require.Len(t, de.Details, 1, "one detail for the one field that holds it")
	assert.Equal(t, "labels.owner", de.Details[0].Field)
	assert.Contains(t, de.Details[0].Message, "email")
	assert.Contains(t, de.Details[0].Message, "2")
	for _, text := range []string{de.Reason, de.Details[0].Message, de.Details[0].Code, err.Error()} {
		assert.NotContains(t, text, secret)
		assert.NotContains(t, text, "example.org")
		assert.NotContains(t, text, "example.com")
	}
}

func TestCheckNoPIIWithTheDetectorDownFailsRetryablyAndNeverPasses(t *testing.T) {
	ctx := context.Background()
	m := piitest.NewMemory()
	m.SetDown(true)
	err := domain.CheckNoPII(ctx, m, domain.AppScope("care"),
		domain.PIIValue{Field: "external_id", Where: domain.PIIWhereExternalID, Value: "order-1042"})
	require.Error(t, err, "an unchecked value is not a clean one")
	assert.True(t, domain.HasCode(err, domain.CodePIIDetectorUnavailable))
	assert.True(t, domain.IsRetryable(err))
}

type brokenDetector struct{}

func (brokenDetector) Detect(context.Context, domain.ScopeKey, string, string) (domain.PIIFinding, error) {
	return domain.PIIFinding{}, errors.New("connection reset by peer at 10.0.0.7")
}

func TestCheckNoPIIMakesAnEmbeddersPlainErrorRetryableAndKeepsItsCauseOutOfTheReason(t *testing.T) {
	err := domain.CheckNoPII(context.Background(), brokenDetector{}, domain.AppScope("care"),
		domain.PIIValue{Field: "external_id", Where: domain.PIIWhereExternalID, Value: "ann@example.com"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePIIDetectorUnavailable))
	assert.True(t, domain.IsRetryable(err))
	de := domain.As(err)
	require.NotNil(t, de)
	assert.False(t, strings.Contains(de.Reason, "ann@example.com"), "the value is never in a reason")
}

func TestCheckNoPIIRefusesABadScope(t *testing.T) {
	err := domain.CheckNoPII(context.Background(), piitest.NewMemory(), domain.ScopeKey("nope"),
		domain.PIIValue{Field: "f", Where: domain.PIIWhereLabel, Value: "x"})
	assert.True(t, domain.HasCode(err, "req.invalid"))
}

func TestPIIKindsSummaryCountsEachKind(t *testing.T) {
	got := domain.PIISummary([]domain.PIISpan{{Kind: "email"}, {Kind: "card"}, {Kind: "email"}})
	assert.Equal(t, "card 1, email 2", got)
	assert.Equal(t, "personal data", domain.PIISummary(nil))
}
