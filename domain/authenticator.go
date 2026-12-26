package domain

import (
	"context"
	"net"
	"net/url"
	"strings"
)

// Credential is the request's authorization material, as the edge read it
// (docs/2026-11-11-design-identity.md §2.1). The edge builds it once per request, so
// no authenticator parses a header.
type Credential struct {
	// Scheme is the Authorization header's scheme, lower-cased ("bearer",
	// "dpop", ...), "" when the request has no Authorization header. A
	// header that is not "<scheme> <token>" never reaches an
	// authenticator: the edge refuses it (auth.unauthenticated).
	Scheme string
	// Token is the header's credential after the scheme, as sent.
	Token string
	// Proof is the request's proof-of-possession header as sent (RFC
	// 9449's DPoP header), "" when it sends none. A key-bound authenticator
	// checks it against Method and URL.
	Proof string
	// Method is the request's HTTP method as the edge received it ("GET",
	// "POST"): what a proof's htm claim (RFC 9449 §4.3) is compared with,
	// exactly (the method is case-sensitive).
	Method string
	// URL is the request's URL as RFC 9449 §4.3 compares a proof's htu
	// claim: the scheme, the host (and the port when it is not the
	// scheme's default) and the path, with no query and no fragment. The
	// edge builds it from the node's configured public origin
	// (--public-url), never from the Host header or any X-Forwarded-*
	// header, which a caller controls; a node with no public origin leaves
	// it "", and an authenticator that needs it refuses (a proof it cannot
	// bind to this request is no proof). Compare it with SameHTU.
	URL string
	// Local is true when the request came from the loopback interface and
	// carries no forwarding header (Forwarded, X-Forwarded-For): the one fact
	// the local profile's loopback trust needs.
	Local bool
}

// Presented says whether the request presented a credential at all (an
// Authorization header).
func (c Credential) Presented() bool { return c.Scheme != "" }

// CredentialBearer is the scheme of a bearer token (RFC 6750), the one
// every built-in authenticator handles.
const CredentialBearer = "bearer"

// Authenticator turns a credential into the caller's identity. ok false:
// the credential is not this authenticator's to judge, and the next one
// looks. ok with an error: it was, and it failed.
//
// The contract every implementation keeps (docs/2026-11-11-design-identity.md §2.2,
// checked by auth/authtest): it answers who presented the credential and
// never what that caller may do; it steps aside from a credential it does
// not recognize with no error and no side effect, and only the local
// profile's loopback trust handles an empty credential; the identity it
// answers is well formed (a subject, a well-formed audience that is never
// anonymous or authenticated, Internal false); a recognized credential
// that fails is auth.unauthenticated with a reason that never echoes it,
// and a provider that cannot decide is unavailable (retryable), never
// auth.forbidden; time is the injected clock; a done context is refused
// as unavailable and reads nothing; nothing of the credential is logged or
// recorded but its class of failure.
type Authenticator interface {
	Authenticate(ctx context.Context, c Credential) (id Identity, ok bool, err error)
}

// SameHTU says whether two URLs are the same request target as RFC 9449
// §4.3 compares a proof's htu claim with the request's URL: scheme and host
// compare without case, a scheme's default port is the same as none (RFC
// 3986 §6.2.3), the query and the fragment are ignored, an empty path is
// "/", and the path compares exactly (case-sensitive, no trailing-slash
// folding). A URL that is empty, relative, unparseable or carries userinfo
// is the same as nothing: false, even against itself. An authenticator
// compares a proof's htu with Credential.URL through it.
func SameHTU(a, b string) bool {
	x, ok := NormalizeHTU(a)
	if !ok {
		return false
	}
	y, ok := NormalizeHTU(b)
	return ok && x == y
}

// NormalizeHTU is the form SameHTU compares: "<scheme>://<host>[:<port>]<path>"
// with the scheme and host lower-cased, a default port dropped, no query and
// no fragment. ok false for a URL SameHTU would never match.
func NormalizeHTU(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Opaque != "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", false
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	return scheme + "://" + host + path, true
}
