package httpapi

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The auth cookies (docs/model.md §4, "The auth cookies"): a deployment with
// an authenticator of its own (arbor.WithAuthenticator) whose single sign-on
// leaves the token in a cookie declares the cookie and the scheme its value is
// presented under (--auth-cookie <name>=<scheme>, repeatable;
// arbor.WithAuthCookie, callable more than once). The edge gathers the
// candidates (the Authorization header, when the request has one, and the
// value of each declared cookie, in the order declared, and no other cookie)
// as one domain.Credential and the authenticator chooses among them and says
// which it used. The node's own authenticators take the header first, then
// the cookies in order, and never a cookie in place of a header they refuse.
// Off by default.
//
// A browser sends a cookie by itself, so the edge holds a request whose
// chosen candidate is a cookie to rules the header's is not, whichever
// authenticator chose it:
//
//   - A cookie reaches an authenticator only on a same-origin request (the
//     standard library's http.CrossOriginProtection: Sec-Fetch-Site, else
//     Origin against Host and the public URL). On a request from another
//     origin, listed in --cors-origins or not, the edge drops the cookies
//     before it asks: with no Authorization header left, a safe method is
//     anonymous, and where the request could change something (a method that
//     is not safe, and the GET routes in effectfulGets) it is refused,
//     auth.forbidden.cross_origin, with a reason that says why. A listed
//     origin's page can never act as, or read as, the signed-in person, and
//     no authenticator, honest or not, is the one that keeps it so.
//   - A candidate's value is a credential: handed to the authenticators,
//     never logged, traced, journaled or passed on.
//   - An empty cookie is no candidate; two cookies of one name with different
//     values are req.invalid.

// CodeCrossOrigin is the refusal of a request that carries only the auth
// cookie and comes from another origin, where it could change something.
const CodeCrossOrigin = domain.CodeForbidden + ".cross_origin"

// AuthCookie names the cookie and the scheme its value is presented under.
// The zero value is off.
type AuthCookie struct {
	Name   string
	Scheme string
}

// On says whether a cookie is named.
func (a AuthCookie) On() bool { return a.Name != "" }

// ParseAuthCookie reads --auth-cookie's "<name>=<scheme>" ("" is off) and
// checks it.
func ParseAuthCookie(spec string) (AuthCookie, error) {
	if spec == "" {
		return AuthCookie{}, nil
	}
	name, scheme, ok := strings.Cut(spec, "=")
	if !ok {
		return AuthCookie{}, domain.Invalid(`--auth-cookie is "<name>=<scheme>"`,
			domain.Detail{Field: "auth_cookie", Code: "format", Message: `--auth-cookie is "<name>=<scheme>", for example corp_sso=sso-jwt`})
	}
	a := AuthCookie{Name: name, Scheme: scheme}
	if a == (AuthCookie{}) {
		// "=" names nothing, and Check reads the zero value as off
		return AuthCookie{}, domain.Invalid("invalid auth cookie",
			domain.Detail{Field: "auth_cookie", Code: "format", Message: `--auth-cookie is "<name>=<scheme>", for example corp_sso=sso-jwt`, Value: spec})
	}
	return a, a.Check()
}

// maxAuthCookieName bounds the name: a cookie name is a short word.
const maxAuthCookieName = 128

// Check refuses a name RFC 6265 does not allow (a token, RFC 2616 §2.2: no
// separator, space or control character) and a scheme the authenticators
// would not be handed (an RFC 7235 token, lower-case, as the edge reads an
// Authorization header's scheme). The zero value is valid: off.
func (a AuthCookie) Check() error {
	if a == (AuthCookie{}) {
		return nil
	}
	var ds []domain.Detail
	if a.Name == "" || len(a.Name) > maxAuthCookieName || !isToken(a.Name, false) {
		ds = append(ds, domain.Detail{Field: "auth_cookie", Code: "name", Message: "the cookie's name is an RFC 6265 token: letters, digits and !#$%&'*+-.^_`|~, at most 128 characters", Value: a.Name})
	}
	if a.Scheme == "" || len(a.Scheme) > maxAuthCookieName || !isToken(a.Scheme, true) {
		ds = append(ds, domain.Detail{Field: "auth_cookie", Code: "scheme", Message: "the scheme is an RFC 7235 token in lower case, as an authenticator reads an Authorization header's (sso-jwt, bearer)", Value: a.Scheme})
	}
	if len(ds) > 0 {
		return domain.Invalid("invalid auth cookie", ds...)
	}
	return nil
}

// isToken says whether s is made of RFC 7230 token characters, with no upper
// case when lower is set.
func isToken(s string, lower bool) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c >= 'A' && c <= 'Z':
			if lower {
				return false
			}
		case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return true
}

// effectfulGets are the GET routes whose request does more than read: the
// consistency checker's sweep holds the node's one check slot and reads rows
// by the thousand. A credential made from the cookie is refused on them from
// another origin as it is on an unsafe method. (Considered and left out: the
// connection callback, which is public and judged by its own state, and the
// tails, whose heal is the same whoever opens them.) TestEffectfulGetsAreRoutes
// holds the list to the route table.
func effectfulGets() map[string]bool {
	return map[string]bool{"GET /v1/admin/check": true}
}

// sameOrigin is http.CrossOriginProtection's judgement of r with the method
// of a write: the protection lets every safe method through, and the cookie
// must not count on a GET from another site either.
func (s *Server) sameOrigin(r *http.Request) bool {
	probe := *r
	probe.Method = http.MethodPost
	return s.crossOrigin.Check(&probe) == nil
}

// newCrossOriginProtection trusts the node's own public origin, so a console
// behind a proxy (the Host header the proxy sends is not the public one) is
// the same origin.
func newCrossOriginProtection(publicURL string) *http.CrossOriginProtection {
	p := http.NewCrossOriginProtection()
	if u, err := url.Parse(strings.TrimSpace(publicURL)); err == nil && u.Host != "" {
		if o, ok := originOf(u.Scheme + "://" + u.Host); ok {
			_ = p.AddTrustedOrigin(o)
		}
	}
	return p
}

// safeMethod is RFC 9110 §9.2.1's: a request that is not meant to change
// anything.
func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// cookieToken is the value of the cookie called name on r: "" when there is
// none or it is empty; req.invalid when two cookies of the name differ (an
// empty one beside a full one differ).
func cookieToken(r *http.Request, name string) (string, error) {
	var tok string
	for i, c := range r.CookiesNamed(name) {
		v := strings.TrimSpace(c.Value)
		if i > 0 && v != tok {
			return "", domain.Invalid("the request carries two cookies of the same name with different values",
				domain.FieldDetail("cookie", "ambiguous", "send one"))
		}
		tok = v
	}
	return tok, nil
}

// credential is the request's credential, read once: the Authorization
// header's candidate (credentialOf) and one for each declared cookie that
// carries a value, in the order declared. Which one counts is the
// authenticator's to say (authenticate asks the edge's rules of its answer).
func (s *Server) credential(r *http.Request) (domain.Credential, error) {
	c, err := credentialOf(r, s.deps.PublicURL)
	if err != nil {
		return c, err
	}
	for _, k := range s.deps.AuthCookies {
		tok, err := cookieToken(r, k.Name)
		if err != nil {
			return domain.Credential{}, err
		}
		if tok != "" {
			c.Cookies = append(c.Cookies, domain.CookieCredential{Name: k.Name, Scheme: k.Scheme, Token: tok})
		}
	}
	return c, nil
}

// dropCrossOriginCookies is the edge's rule for the cookies, made before any
// authenticator is asked, so it never rests on what an authenticator reports.
// On a request from the cookies' own origin nothing changes: the
// authenticator sees every candidate and chooses. On another origin no
// authenticator sees a cookie: they are dropped from the credential. If that
// leaves no Authorization header and the request could change something (a
// method that is not safe, or a route in effectfulGets) it is refused,
// auth.forbidden.cross_origin, before authenticating; else the request is
// authenticated with what is left, the header, or nothing (anonymous), so
// another origin learns nothing of whether a cookie is good.
func (s *Server) dropCrossOriginCookies(r *http.Request, c domain.Credential) (domain.Credential, error) {
	if len(c.Cookies) == 0 || s.sameOrigin(r) {
		return c, nil
	}
	c.Cookies = nil
	if c.Scheme == "" && (!safeMethod(r.Method) || effectfulGets()[r.Pattern]) {
		return domain.Credential{}, domain.New(CodeCrossOrigin,
			"the sign-in cookie is not accepted on a request from another origin; send the credential in an Authorization header, or make the request from the node's own origin")
	}
	return c, nil
}

// ParseAuthCookies reads every --auth-cookie value ("<name>=<scheme>") and
// checks the set.
func ParseAuthCookies(specs []string) ([]AuthCookie, error) {
	var out []AuthCookie
	for _, spec := range specs {
		a, err := ParseAuthCookie(spec)
		if err != nil {
			return nil, err
		}
		if a.On() {
			out = append(out, a)
		}
	}
	return out, CheckAuthCookies(out)
}

// CheckAuthCookies checks each declared cookie, and that no name is declared
// twice with another scheme (the same declaration twice is one).
func CheckAuthCookies(cs []AuthCookie) error {
	seen := map[string]string{}
	for _, c := range cs {
		if err := c.Check(); err != nil {
			return err
		}
		if scheme, dup := seen[c.Name]; dup && scheme != c.Scheme {
			return domain.Invalid("the cookie "+c.Name+" is declared under two schemes: name one",
				domain.Detail{Field: "auth_cookie", Code: "conflict", Message: "one scheme for the cookie " + c.Name, Value: c.Name})
		}
		seen[c.Name] = c.Scheme
	}
	return nil
}

// UniqueAuthCookies is cs without the declarations repeated whole, in the
// order first declared.
func UniqueAuthCookies(cs []AuthCookie) []AuthCookie {
	var out []AuthCookie
	for _, c := range cs {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}
