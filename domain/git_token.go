package domain

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
)

// GitTokens mints the git credential of a repository from a connection of
// the github_app kind (docs/2026-12-15-design-remote-workspaces.md §6): a
// token narrowed to the one repository and to what the operation needs,
// whose expiry is its own. The node's private key behind it never leaves the
// node; only the token does, and only to the workspace that needs it. The
// root implements it (credentials/githubapp); the coding module asks it.
type GitTokens interface {
	GitToken(ctx context.Context, req GitTokenRequest) (AccessToken, error)
}

// GitAccess is what a token is for: reading is cloning and fetching,
// writing is pushing and saving (which also reads).
type GitAccess string

const (
	GitRead  GitAccess = "read"
	GitWrite GitAccess = "write"
)

// GitTokenRequest is one token asked for: the connection (a recipe's name),
// whose it is (the app and partition the secrets resolve in), the
// repository's remote URL and what the token is for.
type GitTokenRequest struct {
	Connection string
	Context    SecretContext
	Remote     string
	Access     GitAccess
}

// String keeps a request that is logged to what is safe to read: the remote
// may carry a user's name, so only its path shows.
func (r GitTokenRequest) String() string {
	return fmt.Sprintf("GitTokenRequest{%s %s %s}", r.Connection, RepositoryOf(r.Remote), r.Access)
}

// LogValue implements slog.LogValuer.
func (r GitTokenRequest) LogValue() slog.Value { return slog.StringValue(r.String()) }

// RepositoryOf is the owner and name of a repository's remote URL
// ("owner/name", no ".git"): an https URL (https://host/owner/name.git) or an
// scp-like one (git@host:owner/name.git). "" when the URL is neither.
func RepositoryOf(remote string) string {
	remote = strings.TrimSpace(remote)
	var path string
	switch {
	case strings.Contains(remote, "://"):
		u, err := url.Parse(remote)
		if err != nil || u.Host == "" {
			return ""
		}
		path = u.Path
	default:
		_, p, ok := strings.Cut(remote, ":")
		if !ok || strings.Contains(remote[:strings.Index(remote, ":")], "/") {
			return ""
		}
		path = p
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	parts := strings.Split(path, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

// CodeGitTokenRepository is a remote a token cannot be minted for: not an
// owner/name repository URL.
const CodeGitTokenRepository = "req.invalid.git_token_repository"
