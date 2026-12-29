// Package pii is the PII detector that ships with Arbor
// (docs/2026-12-26-design-content-encryption.md §14A): patterns and
// checksums in process, so no value ever leaves the node to be classified.
// It finds identifiers, not sensitive facts ("she is pregnant" holds none),
// and says so: a deployment that needs more gives the node its own
// domain.PIIDetector (arbor.WithPIIDetector).
//
// What it recognises, each by a format and the checksum or rule that
// format has, so a plain number is not taken for one:
//
//   - card: 13 to 19 digits, in one run or the usual groups (4-4-4-x,
//     4-6-5, 4-6-4), a Luhn sum of zero and the length and prefix of a
//     brand (Visa, Mastercard, American Express, Discover, Diners Club,
//     JCB, UnionPay);
//   - iban: two letters, two check digits and the country's groups, 15 to
//     34 characters whose ISO 7064 mod 97-10 remainder is 1;
//   - ssn: a United States social security number's NNN-NN-NNNN with the
//     areas, groups and serials the SSA never issued refused;
//   - email: local part, "@" and a dotted domain ending in a TLD of two
//     letters or more;
//   - phone: E.164 (a "+" and 8 to 15 digits, with the usual separators)
//     and North American numbers with separators, an area code and an
//     exchange that do not begin with 0 or 1.
//
// It imports domain only and holds no state: one detector is safe for any
// number of goroutines. Go's regular expressions run in time linear in the
// value, so a long value costs a scan and nothing worse.
package pii

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Detector is the built-in domain.PIIDetector.
type Detector struct{}

var _ domain.PIIDetector = (*Detector)(nil)

// New is the built-in detector.
func New() *Detector { return &Detector{} }

// kinds, in the order a value found by two is given to the first.
const (
	kindCard  = "card"
	kindIBAN  = "iban"
	kindSSN   = "ssn"
	kindEmail = "email"
	kindPhone = "phone"
)

var (
	reCardRun     = regexp.MustCompile(`\b\d{13,19}\b`)
	reCardSpace   = regexp.MustCompile(`\b\d{4} \d{4} \d{4} \d{1,7}\b`)
	reCardDash    = regexp.MustCompile(`\b\d{4}-\d{4}-\d{4}-\d{1,7}\b`)
	reCardAmexSp  = regexp.MustCompile(`\b\d{4} \d{6} \d{4,5}\b`)
	reCardAmexDsh = regexp.MustCompile(`\b\d{4}-\d{6}-\d{4,5}\b`)
	reIBAN        = regexp.MustCompile(`\b[A-Z]{2}\d{2}(?: ?[A-Z0-9]{4}){2,7}(?: ?[A-Z0-9]{1,3})?\b`)
	reSSN         = regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)
	reEmail       = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
	rePhoneIntl   = regexp.MustCompile(`\+\d[\d ()./-]{5,18}\d`)
	rePhoneNANP   = regexp.MustCompile(`(?:\(\d{3}\)[ .-]?|\b\d{3}[ .-])\d{3}[ .-]\d{4}\b`)
)

type candidate struct {
	domain.PIISpan
	term string
}

// Detect implements domain.PIIDetector. scope and where are not used: what
// the detector recognises does not depend on the field.
func (*Detector) Detect(ctx context.Context, _ domain.ScopeKey, _ string, value string) (domain.PIIFinding, error) {
	if err := ctx.Err(); err != nil {
		return domain.PIIFinding{}, domain.Unavailable("the PII detector was not called: context done", err)
	}
	f := domain.PIIFinding{Redacted: value}
	if value == "" {
		return f, nil
	}
	var taken []candidate
	free := func(c candidate) bool {
		for _, t := range taken {
			if c.Start < t.End && t.Start < c.End {
				return false
			}
		}
		return true
	}
	add := func(cs []candidate) {
		for _, c := range cs {
			if free(c) {
				taken = append(taken, c)
			}
		}
	}
	add(cards(value))
	add(ibans(value))
	add(ssns(value))
	add(emails(value))
	add(phones(value))
	if len(taken) == 0 {
		return f, nil
	}
	sort.Slice(taken, func(i, j int) bool { return taken[i].Start < taken[j].Start })
	var b strings.Builder
	last, terms := 0, map[string]bool{}
	for _, c := range taken {
		f.Spans = append(f.Spans, c.PIISpan)
		b.WriteString(value[last:c.Start])
		b.WriteString("[" + strings.ToUpper(c.Kind) + "]")
		last = c.End
		if c.term != "" {
			terms[c.term] = true
		}
	}
	b.WriteString(value[last:])
	f.Flagged, f.Redacted = true, b.String()
	for t := range terms {
		f.Terms = append(f.Terms, t)
	}
	sort.Strings(f.Terms)
	return f, nil
}

func digitsOf(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// ---- card -----------------------------------------------------------------

func cards(v string) []candidate {
	var out []candidate
	for _, re := range []*regexp.Regexp{reCardRun, reCardSpace, reCardDash, reCardAmexSp, reCardAmexDsh} {
		for _, ix := range re.FindAllStringIndex(v, -1) {
			if ix[0] > 0 && v[ix[0]-1] == '+' {
				continue // a "+" before the digits makes a phone number (E.164), not a card
			}
			d := digitsOf(v[ix[0]:ix[1]])
			if luhn(d) && cardBrand(d) {
				out = append(out, candidate{domain.PIISpan{Kind: kindCard, Start: ix[0], End: ix[1]}, "last4:" + d[len(d)-4:]})
			}
		}
	}
	return out
}

// luhn is the Luhn mod 10 check of a string of digits.
func luhn(d string) bool {
	sum, double := 0, false
	for i := len(d) - 1; i >= 0; i-- {
		n := int(d[i] - '0')
		if double {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		double = !double
	}
	return len(d) > 0 && sum%10 == 0
}

func prefix(d string, n int) int {
	v := 0
	for i := 0; i < n; i++ {
		v = v*10 + int(d[i]-'0')
	}
	return v
}

// cardBrand says the digits have the length and the prefix of a major brand.
func cardBrand(d string) bool {
	n := len(d)
	switch {
	case d[0] == '4': // Visa
		return n == 13 || n == 16 || n == 19
	case n == 15 && (d[:2] == "34" || d[:2] == "37"): // American Express
		return true
	case n == 16 && ((prefix(d, 2) >= 51 && prefix(d, 2) <= 55) || (prefix(d, 4) >= 2221 && prefix(d, 4) <= 2720)): // Mastercard
		return true
	case n >= 16 && n <= 19 && (d[:4] == "6011" || d[:2] == "65" || (prefix(d, 3) >= 644 && prefix(d, 3) <= 649)): // Discover
		return true
	case n >= 14 && n <= 19 && ((prefix(d, 3) >= 300 && prefix(d, 3) <= 305) || d[:2] == "36" || d[:2] == "38" || d[:2] == "39"): // Diners Club
		return true
	case n >= 16 && n <= 19 && prefix(d, 4) >= 3528 && prefix(d, 4) <= 3589: // JCB
		return true
	case n >= 16 && n <= 19 && d[:2] == "62": // UnionPay
		return true
	}
	return false
}

// ---- iban -----------------------------------------------------------------

func ibans(v string) []candidate {
	var out []candidate
	for _, ix := range reIBAN.FindAllStringIndex(v, -1) {
		s := strings.ReplaceAll(v[ix[0]:ix[1]], " ", "")
		if len(s) >= 15 && len(s) <= 34 && ibanMod97(s) {
			out = append(out, candidate{domain.PIISpan{Kind: kindIBAN, Start: ix[0], End: ix[1]}, "country:" + s[:2]})
		}
	}
	return out
}

// ibanMod97 is ISO 7064 mod 97-10 over the IBAN moved four characters
// left, letters as 10 to 35: a valid IBAN leaves 1.
func ibanMod97(s string) bool {
	r := s[4:] + s[:4]
	rem := 0
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c >= '0' && c <= '9':
			rem = (rem*10 + int(c-'0')) % 97
		case c >= 'A' && c <= 'Z':
			rem = (rem*100 + int(c-'A') + 10) % 97
		default:
			return false
		}
	}
	return rem == 1
}

// ---- ssn ------------------------------------------------------------------

func ssns(v string) []candidate {
	var out []candidate
	for _, ix := range reSSN.FindAllStringIndex(v, -1) {
		s := v[ix[0]:ix[1]]
		area, group, serial := s[:3], s[4:6], s[7:]
		if area == "000" || area == "666" || area[0] == '9' || group == "00" || serial == "0000" {
			continue
		}
		out = append(out, candidate{domain.PIISpan{Kind: kindSSN, Start: ix[0], End: ix[1]}, ""})
	}
	return out
}

// ---- email ----------------------------------------------------------------

func emails(v string) []candidate {
	var out []candidate
	for _, ix := range reEmail.FindAllStringIndex(v, -1) {
		s := v[ix[0]:ix[1]]
		at := strings.LastIndexByte(s, '@')
		out = append(out, candidate{domain.PIISpan{Kind: kindEmail, Start: ix[0], End: ix[1]}, "domain:" + strings.ToLower(s[at+1:])})
	}
	return out
}

// ---- phone ----------------------------------------------------------------

func phones(v string) []candidate {
	var out []candidate
	for _, ix := range rePhoneIntl.FindAllStringIndex(v, -1) {
		if n := len(digitsOf(v[ix[0]:ix[1]])); n >= 8 && n <= 15 {
			out = append(out, candidate{domain.PIISpan{Kind: kindPhone, Start: ix[0], End: ix[1]}, ""})
		}
	}
	for _, ix := range rePhoneNANP.FindAllStringIndex(v, -1) {
		d := digitsOf(v[ix[0]:ix[1]])
		if len(d) == 10 && d[0] >= '2' && d[3] >= '2' {
			out = append(out, candidate{domain.PIISpan{Kind: kindPhone, Start: ix[0], End: ix[1]}, ""})
		}
	}
	return out
}
