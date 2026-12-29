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
	// Cookies are the other candidates: the value of each cookie the
	// deployment declared (--auth-cookie, arbor.WithAuthCookie), in the
	// order it declared them, one per name, none empty, each under the
	// scheme the deployment gave it. No other cookie is ever read. The
	// candidates of a request are the Authorization header's (Scheme and
	// Token, when it sent one) then these; the authenticator chooses among
	// them and says which it used (Authenticator).
	Cookies []CookieCredential
}

// CookieCredential is one declared cookie's value as a candidate
// credential: the cookie's name, the scheme the deployment declared for it
// (lower case) and the value. The value is a credential: never logged,
// traced or recorded.
type CookieCredential struct {
	Name   string
	Scheme string
	Token  string
}

// CredentialOrigin says which candidate an authenticator used: the zero
// value is the Authorization header, else the declared cookie of that name.
type CredentialOrigin struct {
	Cookie string
}

// FromCookie says whether the candidate was a cookie.
func (s CredentialOrigin) FromCookie() bool { return s.Cookie != "" }

// Presented says whether the request presented a credential at all: an
// Authorization header, or a declared cookie with a value. A request with
// only a cookie has presented one: no authenticator may read it as the
// credential-less caller the local profile's loopback trust is for.
func (c Credential) Presented() bool { return c.Scheme != "" || len(c.Cookies) > 0 }

// Pick is the rule every authenticator of the node's own keeps, "header
// first, then the cookies in declared order": with an Authorization header
// the only candidate it judges is the header's (accept says whether its
// scheme is the authenticator's), never a cookie in its place, so a header
// it rejects is refused and not replaced; with none, the first declared
// cookie whose scheme accept takes. ok is false when there is no such
// candidate. A custom authenticator may choose otherwise.
func (c Credential) Pick(accept func(scheme string) bool) (token string, from CredentialOrigin, ok bool) {
	if c.Scheme != "" {
		if c.Token != "" && accept(c.Scheme) {
			return c.Token, CredentialOrigin{}, true
		}
		return "", CredentialOrigin{}, false
	}
	for _, k := range c.Cookies {
		if k.Token != "" && accept(k.Scheme) {
			return k.Token, CredentialOrigin{Cookie: k.Name}, true
		}
	}
	return "", CredentialOrigin{}, false
}

// CredentialBearer is the scheme of a bearer token (RFC 6750), the one
// every built-in authenticator handles.
const CredentialBearer = "bearer"

// Authenticator turns a credential into the caller's identity, choosing
// among the request's candidates (the Authorization header and the declared
// cookies, Credential.Cookies) and saying which it used (from), an honest
// report for the tests and any audit. The edge's safety rules do not rest on
// it: on a request from another origin the edge drops the cookies before the
// authenticator is asked (httpapi), so no authenticator sees one there.
// ok false:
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
	Authenticate(ctx context.Context, c Credential) (id Identity, from CredentialOrigin, ok bool, err error)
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
