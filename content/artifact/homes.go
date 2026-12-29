package artifact

import (
	"context"
	"net/url"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Scopes says which scope a home's blobs are sealed under, or that the home
// holds nothing to seal.
type Scopes interface {
	// ScopeOf is the scope of home's blobs; sealed is false for a home
	// whose content is not sealed (code: an app's package tarballs). A home
	// no scope is placed on is internal.content_home: the store never
	// guesses a key.
	ScopeOf(ctx context.Context, home string) (scope domain.ScopeKey, sealed bool, err error)
}

// SessionReader is what a session's home needs of the kernel: the session
// row, whose scope (domain.ContentScope) is the scope of everything stored
// under its id. The row is read at each call, never cached (a scope is not
// guessed: docs/2026-12-26-design-content-encryption.md §3.3); the session
// row outlives its content (a purge keeps it as the index).
type SessionReader interface {
	GetSession(ctx context.Context, id string) (domain.Session, error)
}

// HomeScopes is the placement of every home the node uses:
//
//	<session id>                      the session's content scope (domain.ContentScope)
//	artifacts~<app>~p~<partition>     the artifacts module's partition home: the partition's scope
//	artifacts~<app>~app               its app home: the app's scope
//	quality~<app>~p~<partition>~prefixes   the quality module's prefix blobs of a partition: the partition's scope
//	quality~<app>~prefixes                those of a session outside any partition: the app's scope
//	coding~<app>~p~<partition>~outputs    the coding module's kept outputs and screenshots of a partition: the partition's scope
//	coding~<app>~outputs                  those of a session outside any partition: the app's scope
//	catalog~<app>~packages            the app's package tarballs: code, not sealed
//
// A module's home names an app, and the partition only where the module
// keys by partition, so the quality and coding homes take the app's key:
// the home is one per app, its blobs are named by their digest (a case's
// prefix is copied between cases whatever their partitions), and a
// partition's erase reaches them through the module's own rows, not the
// key. Any other name with a '~' is refused.
func HomeScopes(sessions SessionReader) Scopes { return homes{sessions: sessions} }

type homes struct{ sessions SessionReader }

func (h homes) ScopeOf(ctx context.Context, home string) (domain.ScopeKey, bool, error) {
	if !strings.Contains(home, "~") {
		s, err := h.sessions.GetSession(ctx, home)
		if err != nil {
			return "", false, err
		}
		return domain.ContentScope(s), true, nil
	}
	return ModuleHomeScope(home)
}

// ModuleHomeScope is the placement of a module's home (the '~' names above).
func ModuleHomeScope(home string) (domain.ScopeKey, bool, error) {
	bad := func() (domain.ScopeKey, bool, error) {
		return "", false, domain.New(domain.CodeContentHome, "no scope is placed on the blob home "+home)
	}
	scope, sealed, err := moduleHomeScope(home)
	if err != nil || !sealed {
		return scope, sealed, err
	}
	if !scope.Valid() { // an app or a partition no scope admits (a partition never holds a '/')
		return bad()
	}
	return scope, true, nil
}

func moduleHomeScope(home string) (domain.ScopeKey, bool, error) {
	bad := func() (domain.ScopeKey, bool, error) {
		return "", false, domain.New(domain.CodeContentHome, "no scope is placed on the blob home "+home)
	}
	parts := strings.Split(home, "~")
	if len(parts) < 3 {
		return bad()
	}
	app, err := url.PathUnescape(parts[1])
	if err != nil || app == "" {
		return bad()
	}
	switch kind := parts[0]; {
	case kind == "artifacts" && len(parts) == 3 && parts[2] == "app":
		return domain.AppScope(app), true, nil
	case kind == "artifacts" && len(parts) == 4 && parts[2] == "p":
		p, err := url.PathUnescape(parts[3])
		if err != nil || p == "" {
			return bad()
		}
		return domain.PartitionScope(app, p), true, nil
	case kind == "quality" && len(parts) == 3 && parts[2] == "prefixes":
		return domain.AppScope(app), true, nil
	case kind == "coding" && len(parts) == 3 && parts[2] == "outputs":
		return domain.AppScope(app), true, nil
	case kind == "quality" && len(parts) == 5 && parts[2] == "p" && parts[4] == "prefixes",
		kind == "coding" && len(parts) == 5 && parts[2] == "p" && parts[4] == "outputs":
		p, err := url.PathUnescape(parts[3])
		if err != nil || p == "" {
			return bad()
		}
		return domain.PartitionScope(app, p), true, nil
	case kind == "catalog" && len(parts) == 3 && parts[2] == "packages":
		return "", false, nil
	}
	return bad()
}
