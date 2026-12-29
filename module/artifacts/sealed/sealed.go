// Package sealed is the content codec over the artifacts module's store
// (docs/2026-12-26-design-content-encryption.md §9, wave C7): a version's
// merge patch is sealed under the scope its instance lives in (a session
// key: the session's content scope; a partition key: the partition's; the
// app's: the app's, the same placement the blob homes have,
// content/artifact.HomeScopes). The kind, the name (a name, never data:
// it is in the primary key and in scope LIKE), the ref (a keyed digest),
// the sizes, the writer and the call id stay clear.
//
// It imports domain and the module only; the root wires it over the store
// it opens, where the node seals. The module's search runs on the opened
// versions and the blobs the sealed ArtifactStore opens, so it needs no
// change.
package sealed

import (
	"context"
	"encoding/json"
	"time"

	"github.com/loaapp/arbor/domain"
	art "github.com/loaapp/arbor/module/artifacts"
)

// ClassPatch is the class a version's patch is sealed under.
const ClassPatch = "artifacts.patch"

// Store is an artifacts.Store whose patches pass through a codec.
// Embedding forwards the methods that carry no patch.
type Store struct {
	art.Store
	m domain.ModuleSealer
}

var _ art.Store = (*Store)(nil)

// Wrap puts the codec over inner.
func Wrap(inner art.Store, m domain.ModuleSealer) *Store { return &Store{Store: inner, m: m} }

// Unwrap is the store the codec sits over.
func (s *Store) Unwrap() art.Store { return s.Store }

func (s *Store) scopeOf(ctx context.Context, app, scope string) (domain.ScopeKey, error) {
	return s.m.RowScope(ctx, app, art.ScopePartition(scope), art.ScopeSession(scope))
}

func (s *Store) seal(ctx context.Context, v art.Version) (art.Version, error) {
	if len(v.Patch) == 0 {
		return v, nil
	}
	scope, err := s.scopeOf(ctx, v.App, v.Scope)
	if err != nil {
		return art.Version{}, err
	}
	text, err := s.m.Seal(ctx, scope, ClassPatch, string(v.Patch))
	if err != nil {
		return art.Version{}, err
	}
	v.Patch, err = json.Marshal(text)
	return v, err
}

func (s *Store) open(ctx context.Context, scope domain.ScopeKey, v art.Version) (art.Version, error) {
	if len(v.Patch) == 0 {
		return v, nil
	}
	var text string
	if err := json.Unmarshal(v.Patch, &text); err != nil {
		return art.Version{}, domain.New(domain.CodeContentUnsealed, "a stored artifact patch is not sealed on a node that seals its content")
	}
	plain, err := s.m.Open(ctx, scope, ClassPatch, text)
	if err != nil {
		return art.Version{}, err
	}
	v.Patch = json.RawMessage(plain)
	return v, nil
}

func (s *Store) openOne(ctx context.Context, v art.Version) (art.Version, error) {
	if len(v.Patch) == 0 {
		return v, nil
	}
	scope, err := s.scopeOf(ctx, v.App, v.Scope)
	if err != nil {
		return art.Version{}, err
	}
	return s.open(ctx, scope, v)
}

func (s *Store) openAll(ctx context.Context, vs []art.Version) ([]art.Version, error) {
	scopes := map[[2]string]domain.ScopeKey{}
	out := make([]art.Version, len(vs))
	for i, v := range vs {
		if len(v.Patch) == 0 {
			out[i] = v
			continue
		}
		k := [2]string{v.App, v.Scope}
		scope, ok := scopes[k]
		if !ok {
			var err error
			if scope, err = s.scopeOf(ctx, v.App, v.Scope); err != nil {
				return nil, err
			}
			scopes[k] = scope
		}
		var err error
		if out[i], err = s.open(ctx, scope, v); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Put seals the patch and returns the stored version opened.
func (s *Store) Put(ctx context.Context, v art.Version, ifVersion *int) (art.Version, bool, error) {
	sv, err := s.seal(ctx, v)
	if err != nil {
		return art.Version{}, false, err
	}
	got, stored, err := s.Store.Put(ctx, sv, ifVersion)
	if err != nil {
		return got, stored, err
	}
	got, err = s.openOne(ctx, got)
	return got, stored, err
}

// Delete writes the tombstone (it holds no patch) and returns it.
func (s *Store) Delete(ctx context.Context, v art.Version, ifVersion *int) (art.Version, bool, error) {
	sv, err := s.seal(ctx, v)
	if err != nil {
		return art.Version{}, false, err
	}
	got, stored, err := s.Store.Delete(ctx, sv, ifVersion)
	if err != nil {
		return got, stored, err
	}
	got, err = s.openOne(ctx, got)
	return got, stored, err
}

// Get opens the version.
func (s *Store) Get(ctx context.Context, id art.ID, version int) (art.Version, error) {
	v, err := s.Store.Get(ctx, id, version)
	if err != nil {
		return v, err
	}
	return s.openOne(ctx, v)
}

// List opens every version listed.
func (s *Store) List(ctx context.Context, f art.Filter) ([]art.Version, error) {
	vs, err := s.Store.List(ctx, f)
	if err != nil {
		return nil, err
	}
	return s.openAll(ctx, vs)
}

// Versions opens every version of the instance.
func (s *Store) Versions(ctx context.Context, id art.ID) ([]art.Version, error) {
	vs, err := s.Store.Versions(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.openAll(ctx, vs)
}

// CopySession copies the sealed patches as they stand, which open under the
// destination only where its content is sealed under the source's scope (a
// fork's is); two sessions of different scopes are refused
// (conflict.content_scope).
func (s *Store) CopySession(ctx context.Context, app, from, to string, asOf time.Time) error {
	a, err := s.m.SessionScope(ctx, from)
	if err != nil {
		return err
	}
	b, err := s.m.SessionScope(ctx, to)
	if err != nil {
		return err
	}
	if a != b {
		return domain.New(domain.CodeContentScopeMismatch, "the artifacts of session "+from+" are sealed under "+string(a)+" and cannot be copied to session "+to+", whose content is sealed under "+string(b))
	}
	return s.Store.CopySession(ctx, app, from, to, asOf)
}
