package pii_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/pii"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/piitest"
)

func TestBuiltinHoldsTheContract(t *testing.T) {
	piitest.Run(t, func(t *testing.T) piitest.Harness {
		return piitest.Harness{
			Detector: pii.New(),
			Flagged: []piitest.Sample{
				{Value: "ann.lee+crm@example.co.uk", Kind: "email"},
				{Value: "pay 4111 1111 1111 1111 now", Kind: "card"},
				{Value: "GB82 WEST 1234 5698 7654 32", Kind: "iban"},
				{Value: "ssn 078-05-1120", Kind: "ssn"},
				{Value: "+44 20 7946 0958", Kind: "phone"},
				{Value: "(415) 555-2671 or bob@example.org", Kind: "phone"},
				{Value: "café ann@example.com", Kind: "email"},
			},
			Clean: []string{"", "order-1042", "tenant/blue", "3f2b8c1e-9d4a-4b6e-8f1a-2c7d5e9a0b31", "1766966400", "2026-12-29", "[EMAIL] wrote to [PHONE]"},
		}
	})
}

func detect(t *testing.T, v string) domain.PIIFinding {
	t.Helper()
	f, err := pii.New().Detect(context.Background(), domain.AppScope("care"), domain.PIIWhereExternalID, v)
	require.NoError(t, err)
	return f
}

func kinds(f domain.PIIFinding) []string {
	var out []string
	for _, s := range f.Spans {
		out = append(out, s.Kind)
	}
	return out
}

func TestCardNumbersNeedTheLuhnCheckAndABrandPrefix(t *testing.T) {
	for _, v := range []string{
		"4111111111111111", "4111-1111-1111-1111", "5555555555554444", "2221000000000009", "378282246310005",
		"6011111111111117", "3530111333300000", "30569309025904",
	} {
		assert.Equal(t, []string{"card"}, kinds(detect(t, v)), v)
	}
	for _, v := range []string{
		"4111111111111112",     // fails Luhn
		"1234567890123452",     // passes Luhn, no brand has that prefix
		"411111111111",         // too short
		"41111111111111111111", // too long
		"20261229120000",       // a timestamp
		"1766966400123",        // a millisecond clock
	} {
		assert.False(t, detect(t, v).Flagged, v)
	}
}

func TestIBANNeedsTheMod97Check(t *testing.T) {
	for _, v := range []string{"GB82WEST12345698765432", "GB82 WEST 1234 5698 7654 32", "DE89370400440532013000", "FR1420041010050500013M02606"} {
		assert.Equal(t, []string{"iban"}, kinds(detect(t, v)), v)
	}
	assert.False(t, detect(t, "GB82 WEST 1234 5698 7654 33").Flagged)
	assert.False(t, detect(t, "XX00ABCD").Flagged)
}

func TestSSNRulesRefuseTheAreasTheSSAnevergave(t *testing.T) {
	assert.Equal(t, []string{"ssn"}, kinds(detect(t, "078-05-1120")))
	for _, v := range []string{"000-12-3456", "666-12-3456", "900-12-3456", "999-12-3456", "123-00-4567", "123-45-0000"} {
		assert.False(t, detect(t, v).Flagged, v)
	}
}

func TestPhonesAreInternationalWithAPlusOrNorthAmericanWithSeparators(t *testing.T) {
	for _, v := range []string{"+44 20 7946 0958", "+1 (415) 555-2671", "+4915112345678", "(415) 555-2671", "415-555-2671", "415.555.2671"} {
		assert.Equal(t, []string{"phone"}, kinds(detect(t, v)), v)
	}
	for _, v := range []string{"123-456-7890", "415-155-2671", "+12", "+1234567890123456789", "4155552671", "1234-5678"} {
		assert.False(t, detect(t, v).Flagged, v)
	}
}

func TestEmailNeedsALocalPartADomainAndATLD(t *testing.T) {
	assert.Equal(t, []string{"email"}, kinds(detect(t, "ann.lee+tag@sub.example.co.uk")))
	for _, v := range []string{"ann@", "@example.com", "ann@example", "not an email", "a@b.c"} {
		assert.False(t, detect(t, v).Flagged, v)
	}
}

func TestFindingsRedactWithTypedMarkersAndGiveSafeTerms(t *testing.T) {
	f := detect(t, "mail Ann@Example.COM, card 4111 1111 1111 1111, iban GB82WEST12345698765432")
	assert.Equal(t, "mail [EMAIL], card [CARD], iban [IBAN]", f.Redacted)
	assert.Equal(t, []string{"card", "email", "iban"}, kinds2(f))
	assert.Equal(t, []string{"country:GB", "domain:example.com", "last4:1111"}, f.Terms)
	for _, term := range f.Terms {
		assert.NotContains(t, term, "Ann")
		assert.NotContains(t, term, "WEST")
	}
}

func kinds2(f domain.PIIFinding) []string {
	got := kinds(f)
	// spans are in value order; the test wants them by kind
	out := append([]string(nil), got...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func TestACardIsNotAlsoAPhone(t *testing.T) {
	f := detect(t, "4111 1111 1111 1111")
	assert.Equal(t, []string{"card"}, kinds(f))
	assert.Equal(t, "[CARD]", f.Redacted)
}

func TestOffsetsAreBytesOfTheOriginalValue(t *testing.T) {
	v := "café ann@example.com"
	f := detect(t, v)
	require.Len(t, f.Spans, 1)
	assert.Equal(t, "ann@example.com", v[f.Spans[0].Start:f.Spans[0].End])
	assert.Equal(t, "café [EMAIL]", f.Redacted)
}

func TestALongValueIsLinear(t *testing.T) {
	v := strings.Repeat("4111 ", 20000) + strings.Repeat("a", 200000) + "ann@example.com"
	f := detect(t, v)
	assert.True(t, f.Flagged)
}
