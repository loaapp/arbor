package auth

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The node's authenticators are domain.Authenticator (model.md §4,
// docs/2026-11-11-design-identity.md §2): a credential the edge read in, an identity
// or a refusal out. Each has one job and knows nothing about scopes beyond
// what its credential carries; a deployment adds its own beside them
// (arbor.WithAuthenticator), never in place of the chain's rule.

// CodeAuthenticator is a configured authenticator answering an identity
// it may not produce (a reserved audience, no subject, Internal): the
// deployment's bug, not the caller's (docs/2026-11-11-design-identity.md §7).
const CodeAuthenticator = "internal.authenticator"

// Chain tries each link in order; the first that handles the credential
// decides. None handling an empty credential means the caller is anonymous;
// none handling a credential that was presented is auth.unauthenticated,
// so a caller never loses its credential silently.
type Chain struct {
	Links  []domain.Authenticator // in order; the node's own marked with Builtin
	Logger *slog.Logger           // where a refused identity is logged; nil = discard
}

// Builtin marks an authenticator as one of the node's own (users, jwt,
// local, none): the composition root marks the ones it builds, and only a
// marked authenticator's identity may carry a reserved audience (the
// platform's service, a session token's anonymous) or be Internal. A
// composer never marks its own.
func Builtin(a domain.Authenticator) domain.Authenticator { return builtin{a} }

type builtin struct{ domain.Authenticator }

// Authenticate implements domain.Authenticator.
func (c Chain) Authenticate(ctx context.Context, cred domain.Credential) (domain.Identity, domain.CredentialOrigin, bool, error) {
	if err := done(ctx); err != nil {
		return domain.Identity{}, domain.CredentialOrigin{}, true, err
	}
	for i, a := range c.Links {
		id, from, handled, err := a.Authenticate(ctx, cred)
		if err != nil {
			return domain.Identity{}, domain.CredentialOrigin{}, true, err
		}
		if !handled {
			continue
		}
		if _, own := a.(builtin); !own {
			// The rule that keeps an outside issuer (or a deployment's
			// authenticator mapping its claims) from minting the
			// platform's identity: only the node's own authenticators may
			// answer the reserved service audience, which makes a caller
			// the platform's machinery (domain.KindOf), or anything else
			// no credential may carry (anonymous, authenticated, no
			// subject, a malformed audience, Internal).
			if why := outsideRefusal(id); why != "" {
				c.logger().ErrorContext(ctx, "authenticator answered an identity it may not produce",
					slog.Int("link", i), slog.String("why", why))
				return domain.Identity{}, domain.CredentialOrigin{}, true, domain.New(CodeAuthenticator, "the node's authenticator answered an identity it may not produce")
			}
		}
		return id, from, true, nil
	}
	if cred.Presented() {
		return domain.Identity{}, domain.CredentialOrigin{}, true, domain.Unauthenticated("credential scheme not accepted")
	}
	return domain.Anonymous(), domain.CredentialOrigin{}, false, nil
}

func (c Chain) logger() *slog.Logger {
	if c.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return c.Logger
}

// outsideRefusal says why an identity from an authenticator that is not
// the node's own is refused, "" when it is not (the contract's point 3).
func outsideRefusal(id domain.Identity) string {
	switch {
	case id.Subject == "":
		return "no subject"
	case !domain.ValidAudience(id.Audience):
		return "malformed audience"
	case id.Audience.Reserved():
		return fmt.Sprintf("reserved audience %s", id.Audience)
	case id.Internal:
		return "internal identity"
	}
	return ""
}

// done refuses a done context as unavailable, before anything is read
// (the contract's point 6).
func done(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("authentication: the caller's context is done", err)
	}
	return nil
}

// bearer is the credential's bearer token, chosen as every authenticator of
// the node's own chooses (domain.Credential.Pick): the Authorization header's
// when the request has one, else the first declared cookie presented as a
// bearer token; from says which.
func bearer(c domain.Credential) (tok string, from domain.CredentialOrigin, ok bool) {
	return c.Pick(func(scheme string) bool { return scheme == domain.CredentialBearer })
}

// Verifier turns a bearer token into an identity; *Issuer is one.
type Verifier interface {
	Verify(ctx context.Context, token string) (domain.Identity, error)
}

// JWT authenticates Arbor's self-signed bearer tokens: any bearer token is
// its to judge.
type JWT struct {
	Verifier Verifier
}

// Authenticate implements domain.Authenticator.
func (j JWT) Authenticate(ctx context.Context, c domain.Credential) (domain.Identity, domain.CredentialOrigin, bool, error) {
	if err := done(ctx); err != nil {
		return domain.Identity{}, domain.CredentialOrigin{}, true, err
	}
	tok, from, ok := bearer(c)
	if !ok {
		return domain.Identity{}, domain.CredentialOrigin{}, false, nil
	}
	id, err := j.Verifier.Verify(ctx, tok)
	if err != nil {
		return domain.Identity{}, domain.CredentialOrigin{}, true, err
	}
	return id, from, true, nil
}

// Local is the local profile's authenticator (model.md §16): the operator
// of the machine. A bearer credential that is the static token (kept in
// the data dir) is the operator; with TrustLoopback, so is a request from
// this machine that carries no credentials at all (Credential.Local),
// which is what lets the CLI and the embedded UI work with nothing to
// configure. The edge sets Credential.Local only for a request that is not
// cross-site and was sent to a loopback or the public host
// (httpapi/credential.go), so a web page cannot ride this trust. It answers only for its own token and steps aside otherwise.
type Local struct {
	Token         string // "" = no static token
	TrustLoopback bool   // trust credential-less callers on the loopback interface
	Subject       string // default "local"
	Audience      domain.Audience
	Scopes        []string // default AllScopes
}

// AllScopes is every coarse scope (domain.CoarseScopes): what the
// machine's operator holds, packages:read included, so npm on the machine
// pulls from the local node's registry with no token.
func AllScopes() []string { return domain.CoarseScopes() }

// Authenticate implements domain.Authenticator.
//
// A request that presents a candidate of any kind (a header, or a declared
// cookie with a value) is not credential-less: the loopback trust is only for
// a caller that sent nothing, so a cookie-only request on this machine is
// judged by its cookie (bearer scheme and the static token: the operator) or
// stepped aside from, never taken for the operator without a credential.
func (l Local) Authenticate(ctx context.Context, c domain.Credential) (domain.Identity, domain.CredentialOrigin, bool, error) {
	if err := done(ctx); err != nil {
		return domain.Identity{}, domain.CredentialOrigin{}, true, err
	}
	if c.Presented() {
		tok, from, ok := bearer(c)
		if ok && l.Token != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(l.Token)) == 1 {
			return l.identity(), from, true, nil
		}
		return domain.Identity{}, domain.CredentialOrigin{}, false, nil // somebody else's credential
	}
	// No credentials at all: the edge says whether the request came from
	// this machine unproxied.
	if l.TrustLoopback && c.Local {
		return l.identity(), domain.CredentialOrigin{}, true, nil
	}
	return domain.Identity{}, domain.CredentialOrigin{}, false, nil
}

func (l Local) identity() domain.Identity {
	id := domain.Identity{Subject: l.Subject, Audience: l.Audience, Scopes: slices.Clone(l.Scopes)}
	if id.Subject == "" {
		id.Subject = "local"
	}
	if id.Audience == "" {
		id.Audience = domain.AudienceEmployee
	}
	if id.Scopes == nil {
		id.Scopes = AllScopes()
	}
	return id
}

// IsLoopback says whether a remote address (host:port) is the loopback
// interface.
func IsLoopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	return domain.IsLoopbackHost(strings.Trim(host, "[]"))
}

// None authenticates nothing: it steps aside for every credential, so a
// caller with none is anonymous and one that presents a credential is
// refused by the chain.
type None struct{}

// Authenticate implements domain.Authenticator.
func (None) Authenticate(ctx context.Context, _ domain.Credential) (domain.Identity, domain.CredentialOrigin, bool, error) {
	if err := done(ctx); err != nil {
		return domain.Identity{}, domain.CredentialOrigin{}, true, err
	}
	return domain.Identity{}, domain.CredentialOrigin{}, false, nil
}

// Authorize is the second layer: the coarse scopes an identity holds by who
// it is, unioned with what its credential carried. resolver nil adds none.
func Authorize(id domain.Identity, resolver ScopeResolver) domain.Identity {
	if resolver == nil {
		return id
	}
	id.Scopes = union(id.Scopes, resolver.Scopes(id))
	return id
}
