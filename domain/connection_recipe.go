package domain

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A connection recipe (docs/2026-11-10-design-connections.md §3) is how a provider
// authorizes: an environment record an admin puts beside the model
// providers, read by every node, named by a bundle's declared connections
// (uses.connections.<name>.provider). It lives in domain, not the catalog,
// because the connections module reads it and a module imports domain only;
// the catalog stores it (catalog.ConnectionRecipe is this type).

// The recipe kinds.
const (
	// RecipeOAuth2 is a provider the admin pre-registered a client at: its
	// authorize, token and (optional) revoke URLs, the client id, the
	// client secret by reference.
	RecipeOAuth2 = "oauth2"
	// RecipeMCP is a remote MCP server whose authorization server is
	// discovered (RFC 9728, RFC 8414) and which the node registers itself
	// with (RFC 7591): its URL alone; Client is what the registration found.
	RecipeMCP = "mcp"
	// RecipeGitHubApp is a GitHub App the node signs in as (RS256, its
	// private key by reference) to mint installation tokens narrowed to one
	// repository (docs/2026-12-15-design-remote-workspaces.md §6). No person
	// authorizes it and no flow runs: the coding module's
	// coding.repo.<alias>.connection names it.
	RecipeGitHubApp = "github_app"
)

// DefaultGitHubAPI is the REST API a github_app recipe mints at when it
// names no api_url (GitHub Enterprise Server names its own).
const DefaultGitHubAPI = "https://api.github.com"

// The token endpoint's client authentication: HTTP Basic (RFC 6749
// §2.3.1, the default) or the client's id and secret in the form body.
const (
	TokenAuthBasic = "basic"
	TokenAuthPost  = "post"
)

// ConnectionRecipe is one provider recipe. The JSON form is the wire's and
// the stored body's.
type ConnectionRecipe struct {
	Name string `json:"name"` // ValidRecipeName: "github", "atlassian-mcp"
	Kind string `json:"kind"` // oauth2 | mcp
	// oauth2: where a person authorizes, where the code is exchanged and a
	// token refreshed, where one is revoked (optional: RFC 7009).
	AuthorizeURL string `json:"authorize_url,omitempty"`
	TokenURL     string `json:"token_url,omitempty"`
	RevokeURL    string `json:"revoke_url,omitempty"`
	// ClientID is the client the admin registered at the provider;
	// ClientSecret its secret, a reference ("secret:<name>", "${NAME}")
	// resolved at the exchange, never a literal.
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	// Scopes is what the provider offers, as the admin lists it: a
	// declaration asking for one the list lacks is warned of at publish.
	// Empty: any.
	Scopes []string `json:"scopes,omitempty"`
	// PKCE is whether the flow sends a PKCE challenge (RFC 7636; S256):
	// nil is true. An mcp recipe always does.
	PKCE *bool `json:"pkce,omitempty"`
	// TokenAuth is how the client authenticates at the token endpoint:
	// basic (the default) or post.
	TokenAuth string `json:"token_auth,omitempty"`
	// AuthorizeParams are further parameters the provider's authorize URL
	// needs (Atlassian's audience and prompt, Google's access_type).
	AuthorizeParams map[string]string `json:"authorize_params,omitempty"`
	// URL is an mcp recipe's server; Client what the node's registration
	// with its authorization server found (written by the module, never by
	// an admin's put).
	URL    string            `json:"url,omitempty"`
	Client *ConnectionClient `json:"client,omitempty"`
	// github_app: the App's id (or client id), the installation the tokens
	// are minted for, the App's private key by reference (secret:<name>,
	// ${NAME}; PEM, resolved on the node at each mint, never sent anywhere)
	// and the REST API's URL (default DefaultGitHubAPI).
	AppID          string `json:"app_id,omitempty"`
	InstallationID string `json:"installation_id,omitempty"`
	PrivateKey     string `json:"private_key,omitempty"`
	APIURL         string `json:"api_url,omitempty"`
	// Shipped marks a recipe Arbor ships (module/connections/recipes) as
	// the node loaded it: a template an admin completes with a client id
	// and secret. An admin's put clears it.
	Shipped   bool      `json:"shipped,omitempty"`
	Note      string    `json:"note,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
	UpdatedBy string    `json:"updated_by,omitempty"`
}

// ConnectionClient is an mcp recipe's registered client: what the
// authorization server's metadata named and the registration answered.
type ConnectionClient struct {
	ClientID        string    `json:"client_id"`
	Issuer          string    `json:"issuer,omitempty"`
	AuthorizeURL    string    `json:"authorize_url,omitempty"`
	TokenURL        string    `json:"token_url,omitempty"`
	RevokeURL       string    `json:"revoke_url,omitempty"`
	RegistrationURL string    `json:"registration_url,omitempty"`
	RegisteredAt    time.Time `json:"registered_at,omitzero"`
}

// RecipeNamePattern is a recipe's name: a provider's or a module's shape,
// '-' allowed.
const RecipeNamePattern = `^[a-z][a-z0-9_-]{0,31}$`

var (
	githubIDRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	digitsRE   = regexp.MustCompile(`^[0-9]{1,20}$`)
)

var recipeNameRE = regexp.MustCompile(RecipeNamePattern)

// ValidRecipeName reports whether name is a recipe's name.
func ValidRecipeName(name string) bool { return recipeNameRE.MatchString(name) }

// CodeRecipeNotFound is a recipe by name that does not exist.
const CodeRecipeNotFound = "not_found.connection_recipe"

// RecipeNotFound is the error for name.
func RecipeNotFound(name string) error {
	return New(CodeRecipeNotFound, fmt.Sprintf("connection recipe %q not found", name)).WithRetryable(false)
}

// UsesPKCE is whether the flow sends a PKCE challenge.
func (r ConnectionRecipe) UsesPKCE() bool {
	return r.Kind == RecipeMCP || r.PKCE == nil || *r.PKCE
}

// TokenAuthMethod is the token endpoint's client authentication.
func (r ConnectionRecipe) TokenAuthMethod() string {
	if r.TokenAuth == "" {
		return TokenAuthBasic
	}
	return r.TokenAuth
}

// GitHubAPI is a github_app recipe's REST API, without a trailing slash.
func (r ConnectionRecipe) GitHubAPI() string {
	if strings.TrimSpace(r.APIURL) == "" {
		return DefaultGitHubAPI
	}
	return strings.TrimRight(r.APIURL, "/")
}

// Offers is whether the recipe offers scope: it lists it, or lists none.
func (r ConnectionRecipe) Offers(scope string) bool {
	return len(r.Scopes) == 0 || slices.Contains(r.Scopes, scope)
}

// Complete is whether a flow can start from the recipe: an oauth2 recipe
// with its client id, an mcp recipe with its URL.
func (r ConnectionRecipe) Complete() bool {
	if r.Kind == RecipeMCP {
		return strings.TrimSpace(r.URL) != ""
	}
	if r.Kind == RecipeGitHubApp {
		return strings.TrimSpace(r.AppID) != "" && strings.TrimSpace(r.InstallationID) != "" && strings.TrimSpace(r.PrivateKey) != ""
	}
	return strings.TrimSpace(r.ClientID) != "" && r.AuthorizeURL != "" && r.TokenURL != ""
}

// Validate checks a recipe before it is put.
func (r ConnectionRecipe) Validate() error {
	var ds []Detail
	if !ValidRecipeName(r.Name) {
		ds = append(ds, FieldDetail("name", "format", "a recipe's name: a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-'"))
	}
	url := func(field, v string, required bool) {
		switch {
		case strings.TrimSpace(v) == "":
			if required {
				ds = append(ds, FieldDetail(field, "required", "an "+r.Kind+" recipe names its "+strings.ReplaceAll(field, "_", " ")))
			}
		case !httpURL(v):
			ds = append(ds, FieldDetail(field, "format.url", "an absolute http or https URL"))
		}
	}
	switch r.Kind {
	case RecipeOAuth2:
		url("authorize_url", r.AuthorizeURL, true)
		url("token_url", r.TokenURL, true)
		url("revoke_url", r.RevokeURL, false)
		if strings.TrimSpace(r.ClientID) == "" {
			ds = append(ds, FieldDetail("client_id", "required", "an oauth2 recipe names the client registered at the provider"))
		}
	case RecipeMCP:
		url("url", r.URL, true)
	case RecipeGitHubApp:
		if !githubIDRE.MatchString(r.AppID) {
			ds = append(ds, FieldDetail("app_id", "format", "a github_app recipe names its App's id (or client id): letters and digits"))
		}
		if !digitsRE.MatchString(r.InstallationID) {
			ds = append(ds, FieldDetail("installation_id", "format", "a github_app recipe names the installation's numeric id"))
		}
		switch {
		case strings.TrimSpace(r.PrivateKey) == "":
			ds = append(ds, FieldDetail("private_key", "required", "a github_app recipe names its private key, by reference"))
		case !IsSecretRef(r.PrivateKey):
			ds = append(ds, FieldDetail("private_key", "reference",
				"a private key is a reference (secret:<name> to a record of the secret plane, or ${NAME}), never the key itself"))
		}
		ds = append(ds, NodeSecretRefDetails("private_key", r.PrivateKey)...)
		url("api_url", r.APIURL, false)
		if r.ClientID != "" || r.ClientSecret != "" || r.AuthorizeURL != "" || r.TokenURL != "" || r.URL != "" {
			ds = append(ds, FieldDetail("kind", "conflict", "a github_app recipe has no OAuth client, endpoints or server URL"))
		}
	default:
		ds = append(ds, FieldDetail("kind", "enum", "a recipe's kind is oauth2, mcp or github_app"))
	}
	if r.ClientSecret != "" && !IsSecretRef(r.ClientSecret) {
		ds = append(ds, FieldDetail("client_secret", "reference",
			"a client secret is a reference (secret:<name> to a record of the secret plane, or ${NAME}), never the secret itself"))
	}
	ds = append(ds, NodeSecretRefDetails("client_secret", r.ClientSecret)...)
	switch r.TokenAuth {
	case "", TokenAuthBasic, TokenAuthPost:
	default:
		ds = append(ds, FieldDetail("token_auth", "enum", "token_auth is basic or post"))
	}
	seen := map[string]bool{}
	for i, s := range r.Scopes {
		at := fmt.Sprintf("scopes[%d]", i)
		switch {
		case !ValidOAuthScope(s):
			ds = append(ds, FieldDetail(at, "format", "a scope is printable, with no space or quote"))
		case seen[s]:
			ds = append(ds, FieldDetail(at, "duplicate", fmt.Sprintf("scope %q is listed twice", s)))
		}
		seen[s] = true
	}
	for k := range r.AuthorizeParams {
		if strings.TrimSpace(k) == "" {
			ds = append(ds, FieldDetail("authorize_params", "format", "a parameter has a name"))
		}
	}
	if len(ds) > 0 {
		return Invalid("invalid connection recipe", ds...)
	}
	return nil
}

// ValidOAuthScope is RFC 6749 §3.3's scope token: printable ASCII but for
// space, '"' and '\'.
func ValidOAuthScope(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < 0x21 || c > 0x7e || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

func httpURL(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}
