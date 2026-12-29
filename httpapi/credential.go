package httpapi

import (
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// HeaderOnBehalfOf names the subject a service acts for (auth.Delegation,
// docs/2026-10-04-design-access.md §4 "Decided" 2): the edge reads it into its own
// argument, never into the credential.
const HeaderOnBehalfOf = "X-Arbor-On-Behalf-Of"

// headerDPoP is RFC 9449's proof-of-possession header, read into
// Credential.Proof as sent.
const headerDPoP = "DPoP"

// requestURL is the request's URL as the credential carries it (RFC 9449
// §4.3's htu): the node's public origin (--public-url: scheme, host and
// port) and the request's path, no query and no fragment, normalised as
// domain.NormalizeHTU does. The Host header and every forwarding header
// are a caller's to set and are never read; a public URL that is not an
// http(s) origin (or none) gives "", so an authenticator that needs the
// URL refuses rather than trusting one the caller chose. A path on the
// public URL is not used: the API lives at the root.
func requestURL(r *http.Request, publicURL string) string {
	o, err := url.Parse(strings.TrimSpace(publicURL))
	if err != nil || o.Host == "" || o.User != nil {
		return ""
	}
	u := url.URL{Scheme: o.Scheme, Host: o.Host, Path: r.URL.Path, RawPath: r.URL.RawPath}
	n, ok := domain.NormalizeHTU(u.String())
	if !ok {
		return ""
	}
	return n
}

// credentialOf reads a request's authorization material once
// (docs/2026-11-11-design-identity.md §2.1): the Authorization header's scheme
// (lower-cased) and token, the DPoP header as sent, the method and URL (below), and whether the
// request came from the loopback interface with no forwarding header. A
// header that is not "<scheme> <token>" is auth.unauthenticated, before
// any authenticator runs.
func credentialOf(r *http.Request, publicURL string) (domain.Credential, error) {
	c := domain.Credential{
		Method: r.Method,
		URL:    requestURL(r, publicURL),
		Proof:  r.Header.Get(headerDPoP),
		Local:  r.Header.Get("Forwarded") == "" && r.Header.Get("X-Forwarded-For") == "" && loopback(r.RemoteAddr),
	}
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if h == "" {
		return c, nil
	}
	scheme, tok, ok := strings.Cut(h, " ")
	tok = strings.TrimSpace(tok)
	if !ok || scheme == "" || tok == "" {
		return domain.Credential{}, domain.Unauthenticated(`authorization header must be "<scheme> <token>"`)
	}
	c.Scheme, c.Token = strings.ToLower(scheme), tok
	return c, nil
}

// loopback says whether a remote address (host:port) is the loopback
// interface, as auth.IsLoopback does.
func loopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	return domain.IsLoopbackHost(strings.Trim(host, "[]"))
}

// authenticate is who the request's caller is: its candidate credentials,
// read once, through the node's chain behind delegation, which chooses among
// them. The edge decides which candidates an authenticator may see before it
// asks (dropCrossOriginCookies); what the authenticator reports having used is
// never what the safety rules rest on.
func (s *Server) authenticate(r *http.Request) (domain.Identity, bool, error) {
	c, err := s.credential(r)
	if err != nil {
		return domain.Identity{}, true, err
	}
	if c, err = s.dropCrossOriginCookies(r, c); err != nil {
		return domain.Identity{}, true, err
	}
	id, _, handled, err := s.deps.Authentication.Authenticate(r.Context(), c, strings.TrimSpace(r.Header.Get(HeaderOnBehalfOf)))
	return id, handled, err
}
