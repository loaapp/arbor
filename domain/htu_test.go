package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// SameHTU is how a proof's htu claim is compared with Credential.URL
// (RFC 9449 §4.3, with RFC 3986 §6.2.2 and §6.2.3's normalisation): scheme
// and host case-insensitive, a default port the same as none, query and
// fragment ignored, the path exact.
func TestSameHTU(t *testing.T) {
	const base = "https://node.example/v1/me"
	for _, c := range []struct {
		name, a, b string
		want       bool
	}{
		{"identical", base, base, true},
		{"scheme and host case", base, "HTTPS://Node.Example/v1/me", true},
		{"default port", base, "https://node.example:443/v1/me", true},
		{"http default port", "http://node.example/v1/me", "http://node.example:80/v1/me", true},
		{"query ignored", base, "https://node.example/v1/me?a=b", true},
		{"fragment ignored", base, "https://node.example/v1/me#x", true},
		{"other path", base, "https://node.example/v1/sessions", false},
		{"path case", base, "https://node.example/V1/me", false},
		{"trailing slash", base, "https://node.example/v1/me/", false},
		{"other host", base, "https://other.example/v1/me", false},
		{"other port", base, "https://node.example:8443/v1/me", false},
		{"other scheme", base, "http://node.example/v1/me", false},
		{"empty path is root", "https://node.example", "https://node.example/", true},
		{"empty a", "", base, false},
		{"empty both", "", "", false},
		{"relative", base, "/v1/me", false},
		{"unparseable", base, "https://node.example/%zz", false},
		{"userinfo is not a host", base, "https://user@node.example/v1/me", false},
	} {
		assert.Equal(t, c.want, domain.SameHTU(c.a, c.b), c.name)
		assert.Equal(t, c.want, domain.SameHTU(c.b, c.a), c.name+" (symmetric)")
	}
}
