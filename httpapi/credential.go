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
func credentialOf(r *http.Request, publicURL string, p *http.CrossOriginProtection) (domain.Credential, error) {
	c := domain.Credential{
		Method: r.Method,
		URL:    requestURL(r, publicURL),
		Proof:  r.Header.Get(headerDPoP),
		Local:  local(r, publicURL, p),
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

// crossSite judges a request the way a state-changing one is judged, however
// its method reads (a cross-site GET is as hostile to a loopback node as a
// POST: the page may read what it is answered, and a GET may be a route that
// writes): Sec-Fetch-Site must be same-origin or none, and where it is absent
// an Origin must be the Host's. A request with neither header (the CLI, curl,
// Node) is not cross-site.
//
// One judgement serves the loopback trust and the auth cookies (sameOrigin):
// p is the node's CrossOriginProtection (newCrossOriginProtection), which
// trusts the node's own public origin.
func crossSite(p *http.CrossOriginProtection, r *http.Request) bool {
	w := r.Clone(r.Context())
	w.Method = http.MethodPost
	return p.Check(w) != nil
}

// local says whether the request may be trusted as the machine's operator
// (Credential.Local): it came from the loopback interface, carries no
// forwarding header, was not made by a browser for another site (crossSite),
// and was sent to a loopback name or address or to the host of the node's
// public URL. The Host check closes DNS rebinding, where a hostile name that
// resolves to 127.0.0.1 makes its page same-origin with the node; the other
// checks close cross-site requests. A request that fails either is not
// refused here, only not trusted: the chain reads it as it reads any
// credential-less caller.
func local(r *http.Request, publicURL string, p *http.CrossOriginProtection) bool {
	return r.Header.Get("Forwarded") == "" && r.Header.Get("X-Forwarded-For") == "" &&
		loopback(r.RemoteAddr) && hostIsOurs(r.Host, publicURL) && !crossSite(p, r)
}

// hostIsOurs says whether a Host header names this node: localhost, a
// loopback address (any port, an IPv6 literal bracketed), or the host of the
// public URL (its port, the scheme's default where it names none).
func hostIsOurs(host, publicURL string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		if domain.IsLoopbackHost(strings.Trim(h, "[]")) {
			return true
		}
	} else if domain.IsLoopbackHost(strings.Trim(host, "[]")) {
		return true
	}
	o, err := url.Parse(strings.TrimSpace(publicURL))
	if err != nil || o.Host == "" || host == "" {
		return false
	}
	return hostPort(host, o.Scheme) == hostPort(o.Host, o.Scheme)
}

// hostPort is host:port lower-cased, the scheme's default port filled in.
func hostPort(hp, scheme string) string {
	h, p, err := net.SplitHostPort(hp)
	if err != nil {
		h, p = strings.Trim(hp, "[]"), ""
	}
	if p == "" {
		p = "80"
		if scheme == "https" {
			p = "443"
		}
	}
	return net.JoinHostPort(strings.ToLower(h), p)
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
	c = c.WithBodySHA256(newBodyDigest(r).read) // reads nothing until an authenticator asks (body_digest.go)
	id, _, handled, err := s.deps.Authentication.Authenticate(r.Context(), c, strings.TrimSpace(r.Header.Get(HeaderOnBehalfOf)))
	return id, handled, err
}
