// Package githubapp mints a GitHub App's installation access tokens
// (docs/2026-12-15-design-remote-workspaces.md §6, the connection recipe kind
// github_app): the node signs a short assertion (RS256) with the App's private
// key and exchanges it at the REST API for a token narrowed to one repository
// and to the permissions the operation needs (contents read to clone and fetch,
// contents write to push and save). The token lives about an hour; the cache
// is credentials.Source's (one source for each installation, repository and
// permission set, refreshed at two thirds of the token's life, one fetch at a
// time, the current token served until its own expiry and never after).
//
// The private key is read through Config.Secrets at each mint, parsed, used
// and dropped: it is in no cache, no log line, no error text and goes nowhere
// but into the signature. The assertion is never logged either. The token is
// the caller's to hand to one workspace's host; what this package answers for
// a failure carries codes, never what GitHub said.
//
// The JWT is signed with golang-jwt, which the node's own tokens use, rather
// than go-jose (the outside issuer's packages': TestJOSEStaysApart): this is
// the node's own assertion signed with the node's own key, and a second
// library for it would widen that list for nothing. It imports domain and
// credentials.
package githubapp

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/loaapp/arbor/credentials"
	"github.com/loaapp/arbor/domain"
)

const (
	// assertionLife is how long the App's JWT is good for: GitHub allows ten
	// minutes; it is used once, at once.
	assertionLife = 9 * time.Minute
	// assertionBackdate absorbs a clock a little ahead of GitHub's (its own advice).
	assertionBackdate = time.Minute
	maxResponse       = 1 << 20
	apiVersion        = "2022-11-28"
)

// Config is what a Minter is built from.
type Config struct {
	// Recipes reads the github_app recipe a request names.
	Recipes func(ctx context.Context, name string) (domain.ConnectionRecipe, error)
	// Secrets resolves a reference (the recipe's private_key) in a request's
	// context: the node's chain, the app's and partition's records first.
	Secrets func(ctx context.Context, in domain.SecretContext, ref string) (string, error)
	// HTTP carries the requests: the root hands it the node's guarded client.
	HTTP   *http.Client
	Clock  domain.Clock
	Random domain.Random
	Logger *slog.Logger
}

// Minter is the domain.GitTokens of the github_app recipes.
type Minter struct {
	cfg Config
	log *slog.Logger

	mu      sync.Mutex
	closed  bool
	sources map[string]*credentials.Source
}

var _ domain.GitTokens = (*Minter)(nil)

// New is a Minter. It asks nothing of GitHub until a token is wanted.
func New(cfg Config) *Minter {
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 30 * time.Second}
	}
	return &Minter{cfg: cfg, log: log, sources: map[string]*credentials.Source{}}
}

// Close stops the fetches in flight.
func (m *Minter) Close() {
	m.mu.Lock()
	m.closed = true
	srcs := m.sources
	m.sources = map[string]*credentials.Source{}
	m.mu.Unlock()
	for _, s := range srcs {
		s.Close()
	}
}

// GitToken implements domain.GitTokens.
func (m *Minter) GitToken(ctx context.Context, req domain.GitTokenRequest) (domain.AccessToken, error) {
	rec, err := m.cfg.Recipes(ctx, req.Connection)
	if err != nil {
		return domain.AccessToken{}, err
	}
	if rec.Kind != domain.RecipeGitHubApp {
		return domain.AccessToken{}, domain.Invalid(fmt.Sprintf("connection %q is not a github_app recipe", rec.Name),
			domain.FieldDetail("connection", "kind", "a repository's installation token comes from a github_app recipe"))
	}
	if !rec.Complete() {
		return domain.AccessToken{}, domain.New(domain.CodeCredentialRefused,
			fmt.Sprintf("recipe %q is not complete: it needs an app id, an installation id and a private key", rec.Name)).WithRetryable(false)
	}
	repo := domain.RepositoryOf(req.Remote)
	if repo == "" {
		return domain.AccessToken{}, domain.New(domain.CodeGitTokenRepository, "an installation token is minted for an owner/name repository URL").
			WithRetryable(false).WithDetails(domain.FieldDetail("remote", "format", "an https or scp-like git URL naming owner/name"))
	}
	level := "read"
	if req.Access == domain.GitWrite {
		level = "write"
	}
	name := repo[strings.IndexByte(repo, '/')+1:]
	key := strings.Join([]string{rec.Name, rec.AppID, rec.InstallationID, rec.GitHubAPI(), rec.PrivateKey, req.Context.App, req.Context.Partition, repo, level}, "\x00")
	src, err := m.source(key, rec, req.Context, name, level)
	if err != nil {
		return domain.AccessToken{}, err
	}
	return src.Credential(ctx, req.Context)
}

func (m *Minter) source(key string, rec domain.ConnectionRecipe, in domain.SecretContext, repo, level string) (*credentials.Source, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, domain.Unavailable("the GitHub App token source is closed", nil)
	}
	if s := m.sources[key]; s != nil {
		return s, nil
	}
	s := credentials.New(credentials.Config{
		Name: "github_app:" + rec.Name + ":" + repo + ":" + level,
		Fetch: func(ctx context.Context, _ domain.SecretContext) (domain.AccessToken, error) {
			return m.mint(ctx, rec, in, repo, level)
		},
		Clock:  m.cfg.Clock,
		Random: m.cfg.Random,
		Logger: m.log,
	})
	m.sources[key] = s
	return s, nil
}

func refused(reason string, ds ...domain.Detail) error {
	return domain.New(domain.CodeCredentialRefused, reason).WithRetryable(false).WithDetails(ds...)
}

func unavailable(reason string, _ error) error {
	return domain.New(domain.CodeCredentialSource, reason).WithRetryable(true)
}

// mint is one exchange: the App's assertion for an installation token.
func (m *Minter) mint(ctx context.Context, rec domain.ConnectionRecipe, in domain.SecretContext, repo, level string) (domain.AccessToken, error) {
	pemKey, err := m.cfg.Secrets(ctx, in, rec.PrivateKey)
	if err != nil || strings.TrimSpace(pemKey) == "" {
		return domain.AccessToken{}, refused("the App's private key does not resolve: put it with `arbor admin secret set` and name it in the recipe",
			domain.Detail{Field: "private_key", Code: "unresolved"})
	}
	key, err := parseKey(pemKey)
	pemKey = ""
	if err != nil {
		return domain.AccessToken{}, refused("the App's private key is not an RSA key in PEM form (PKCS#1 or PKCS#8)", domain.Detail{Field: "private_key", Code: "format"})
	}
	now := m.cfg.Clock.Now()
	assertion, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer: rec.AppID, IssuedAt: jwt.NewNumericDate(now.Add(-assertionBackdate)), ExpiresAt: jwt.NewNumericDate(now.Add(assertionLife)),
	}).SignedString(key)
	if err != nil {
		return domain.AccessToken{}, refused("the App's assertion could not be signed", domain.Detail{Field: "private_key", Code: "sign"})
	}
	body, _ := json.Marshal(map[string]any{"repositories": []string{repo}, "permissions": map[string]string{"contents": level}})
	endpoint := rec.GitHubAPI() + "/app/installations/" + url.PathEscape(rec.InstallationID) + "/access_tokens"
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return domain.AccessToken{}, refused("the recipe's api_url is not a URL", domain.Detail{Field: "api_url", Code: "format"})
	}
	hreq.Header.Set("Authorization", "Bearer "+assertion)
	hreq.Header.Set("Accept", "application/vnd.github+json")
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("X-GitHub-Api-Version", apiVersion)
	hreq.Header.Set("User-Agent", "Arbor")
	resp, err := m.cfg.HTTP.Do(hreq)
	if err != nil {
		// a transport error's text may carry the URL and what the guard said: neither is kept
		m.log.WarnContext(ctx, "github app: the token endpoint could not be reached", "recipe", rec.Name)
		return domain.AccessToken{}, unavailable("GitHub could not be reached", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	switch {
	case resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK:
		var out struct {
			Token     string    `json:"token"`
			ExpiresAt time.Time `json:"expires_at"`
		}
		if json.Unmarshal(raw, &out) != nil || out.Token == "" || out.ExpiresAt.IsZero() {
			return domain.AccessToken{}, unavailable("GitHub answered what is not an installation token", nil)
		}
		return domain.AccessToken{Value: out.Token, ExpiresAt: out.ExpiresAt}, nil
	case resp.StatusCode == http.StatusUnauthorized:
		m.log.WarnContext(ctx, "github app: the assertion was refused", "recipe", rec.Name, "status", resp.StatusCode)
		return domain.AccessToken{}, refused("GitHub refused the App's assertion: check the recipe's app id and that the private key is the App's",
			domain.Detail{Field: "private_key", Code: "unauthorized"})
	case resp.StatusCode == http.StatusNotFound:
		return domain.AccessToken{}, refused("GitHub does not know the installation: check the recipe's installation id and that the App is installed",
			domain.Detail{Field: "installation_id", Code: "not_found"})
	case resp.StatusCode == http.StatusUnprocessableEntity:
		return domain.AccessToken{}, refused("the installation does not cover the repository, or does not grant the permission: install the App on it with Contents read and write",
			domain.Detail{Field: "repository", Code: "not_covered"})
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500,
		resp.StatusCode == http.StatusForbidden && (resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0"):
		return domain.AccessToken{}, unavailable("GitHub is not answering now", nil)
	case resp.StatusCode == http.StatusForbidden:
		return domain.AccessToken{}, refused("GitHub forbids the App's request: the App or its installation is suspended, or lacks the Contents permission",
			domain.Detail{Field: "installation_id", Code: "forbidden"})
	}
	return domain.AccessToken{}, unavailable(fmt.Sprintf("GitHub answered %d", resp.StatusCode), nil)
}

// parseKey reads an RSA private key in PEM form, PKCS#1 (what GitHub hands
// out) or PKCS#8.
func parseKey(s string) (*rsa.PrivateKey, error) {
	blk, _ := pem.Decode([]byte(s))
	if blk == nil {
		return nil, errors.New("no PEM block")
	}
	if k, err := x509.ParsePKCS1PrivateKey(blk.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("not an RSA key")
	}
	return rk, nil
}
