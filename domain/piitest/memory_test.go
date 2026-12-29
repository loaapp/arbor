package piitest_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/piitest"
)

func TestMemoryHoldsTheContract(t *testing.T) {
	piitest.Run(t, func(t *testing.T) piitest.Harness {
		m := piitest.NewMemory()
		return piitest.Harness{
			Detector: m,
			Flagged: []piitest.Sample{
				{Value: "ann@example.com", Kind: "email"},
				{Value: "call 078-05-1120 today", Kind: "ssn"},
			},
			Clean:   []string{"", "order-1042", "tenant/blue", "[EMAIL] wrote"},
			SetDown: m.SetDown,
		}
	})
}

func TestNoPIIHoldsTheContract(t *testing.T) {
	piitest.Run(t, func(t *testing.T) piitest.Harness {
		return piitest.Harness{Detector: domain.NoPII{}, Clean: []string{"", "ann@example.com", "078-05-1120"}}
	})
}

func TestMemoryTakesItsPatternsFromTheCaller(t *testing.T) {
	m := piitest.NewMemory(piitest.Pattern{Kind: "badge", Expr: `BADGE-\d{4}`, Term: "badge"})
	f, err := m.Detect(context.Background(), domain.AppScope("care"), domain.PIIWhereLabel, "see BADGE-1234 here")
	require.NoError(t, err)
	assert.True(t, f.Flagged)
	assert.Equal(t, "see [BADGE] here", f.Redacted)
	assert.Equal(t, []string{"badge"}, f.Terms)
	f, err = m.Detect(context.Background(), domain.AppScope("care"), domain.PIIWhereLabel, "ann@example.com")
	require.NoError(t, err)
	assert.False(t, f.Flagged, "a table that names no email pattern flags no email")
}

func TestMemoryFailsTheNextCallsAndCountsThem(t *testing.T) {
	m := piitest.NewMemory()
	m.FailNext(2)
	for i := 0; i < 2; i++ {
		_, err := m.Detect(context.Background(), domain.AppScope("care"), domain.PIIWhereLabel, "x")
		require.True(t, domain.HasCode(err, domain.CodePIIDetectorUnavailable))
	}
	_, err := m.Detect(context.Background(), domain.AppScope("care"), domain.PIIWhereLabel, "x")
	require.NoError(t, err)
	assert.Equal(t, 3, m.Calls())
	assert.Equal(t, []string{domain.PIIWhereLabel, domain.PIIWhereLabel, domain.PIIWhereLabel}, m.Wheres())
}
