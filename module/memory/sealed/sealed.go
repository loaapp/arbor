// Package sealed is the content codec over the memory module's store
// (docs/2026-12-26-design-content-encryption.md §9, wave C7): a note's
// description and body are sealed under the scope the note belongs to (a
// session note's session's content scope, a partition note's partition,
// an app note's app), and everything else stays clear: the key, the
// owner, the among and the writer are vocabulary (owner D5: a note key
// may refer to personal data and never holds it; the memory tool says
// so), and the call's recorded result holds nothing but the key, the
// scope and the version.
//
// It imports domain, the module and nothing else; the root wires it over
// the store it opens, where the node seals.
package sealed

import (
	"context"
	"encoding/json"
	"time"

	"github.com/loaapp/arbor/domain"
	mem "github.com/loaapp/arbor/module/memory"
)

// Class is the class a note's description and body are sealed under (the
// associated data of the seal, beside the scope and the key's version).
const (
	ClassDescription = "memory.note.description"
	ClassBody        = "memory.note.body"
	ClassCallDigest  = "memory.call.digest"
)

// Store is a memory.Store whose notes' text passes through a codec.
// Embedding forwards the methods that carry no text (DeleteSession,
// DeletePartition, SessionsAfter, SessionRows, Delete).
type Store struct {
	mem.Store
	m   domain.ModuleSealer
	pii domain.PIIDetector
}

var _ mem.Store = (*Store)(nil)

// Wrap puts the codec over inner.
func Wrap(inner mem.Store, m domain.ModuleSealer) *Store { return &Store{Store: inner, m: m} }

// WithPIIDetector makes the store ask det about a note's key and keep a
// flagged one as its digest form (domain.PIIForm), which the store's unique
// key and every lookup then use in place of the text; the key itself is kept
// sealed beside the note's description (keyEnvelope), so a reader allowed to
// see the note gets its key back. Nil, or domain.NoPII: nothing is asked.
func (s *Store) WithPIIDetector(det domain.PIIDetector) *Store {
	s.pii = det
	return s
}

func (s *Store) guard() domain.PIIGuard { return domain.PIIGuard{Detector: s.pii, Digest: s.m.Cipher} }

// keyEnvelope is what a flagged note's sealed description holds in place of
// the description alone: the key and the description. The row's note key
// begins with domain.PIIFormPrefix, which no other key may, so a reader
// knows an envelope by the key alone.
type keyEnvelope struct {
	Key         string `json:"key"`
	Description string `json:"description"`
}

// storedRef is ref with its key as the store holds it: the digest form when
// the detector flags it, and the key itself otherwise.
func (s *Store) storedRef(ctx context.Context, r mem.Ref) (mem.Ref, bool, error) {
	g := s.guard()
	flagged, err := g.Flagged(ctx, r.App, domain.PIIWhereNoteKey, "key", r.Key)
	if err != nil || !flagged {
		return r, false, err
	}
	form, err := g.Form(ctx, r.App, r.Key)
	r.Key = form
	return r, err == nil, err
}

// formOf is the digest form of key, "" when the node asks no detector.
func (s *Store) formOf(ctx context.Context, app, key string) (string, error) {
	g := s.guard()
	if !g.Active() || key == "" || domain.IsPIIForm(key) {
		return "", nil
	}
	return g.Form(ctx, app, key)
}

// Unwrap is the store the codec sits over.
func (s *Store) Unwrap() mem.Store { return s.Store }

func (s *Store) scopeOfRef(ctx context.Context, r mem.Ref) (domain.ScopeKey, error) {
	return s.m.RowScope(ctx, r.App, r.Partition, r.Session)
}

// open is n with its text opened, under scope.
func (s *Store) open(ctx context.Context, scope domain.ScopeKey, n mem.Note) (mem.Note, error) {
	var err error
	if n.Description, err = s.m.Open(ctx, scope, ClassDescription, n.Description); err != nil {
		return mem.Note{}, err
	}
	if domain.IsPIIForm(n.Key) {
		var e keyEnvelope
		if err := json.Unmarshal([]byte(n.Description), &e); err != nil {
			return mem.Note{}, domain.New(domain.CodeContentUnsealed, "a note stored under a digest key holds no sealed key").WithCause(err)
		}
		n.Key, n.Description = e.Key, e.Description
	}
	if n.Text, err = s.m.Open(ctx, scope, ClassBody, n.Text); err != nil {
		return mem.Note{}, err
	}
	return n, nil
}

// sealedCall replaces the call's request digest, an unkeyed hash of the
// request's text (module/memory/ops.go requestDigest), by a sealed copy of
// it: a clear column of an unkeyed hash of a note's text confirms a guess
// of it. The store hands the first call's digest back on a repeat, so the
// digest comes back opened (the contract: the caller tells another request
// by it); the store never compares it.
func (s *Store) sealedCall(ctx context.Context, scope domain.ScopeKey, c mem.Call) (mem.Call, error) {
	var err error
	c.Digest, err = s.m.Seal(ctx, scope, ClassCallDigest, c.Digest)
	return c, err
}

func (s *Store) openResult(ctx context.Context, scope domain.ScopeKey, r mem.Result) (mem.Result, error) {
	var err error
	r.Digest, err = s.m.Open(ctx, scope, ClassCallDigest, r.Digest)
	return r, err
}

// Delete keys the call's digest.
func (s *Store) Delete(ctx context.Context, ref mem.Ref, call mem.Call) (mem.Result, error) {
	scope, err := s.scopeOfRef(ctx, ref)
	if err != nil {
		return mem.Result{}, err
	}
	call, err = s.sealedCall(ctx, scope, call)
	if err != nil {
		return mem.Result{}, err
	}
	stored, _, err := s.storedRef(ctx, ref)
	if err != nil {
		return mem.Result{}, err
	}
	r, err := s.Store.Delete(ctx, stored, call)
	if err != nil {
		return r, err
	}
	if r.Key == stored.Key { // a repeated call answers with its first result, whatever its key
		r.Key = ref.Key
	}
	return s.openResult(ctx, scope, r)
}

// Put seals the description and the body. A write whose text is the note's
// already stores nothing (the contract): the stored note is read and opened
// and, when it says what the write says, the write carries the stored
// sealed text, which the store finds equal to its own (a sealed text is
// never equal to another sealing of the same plaintext). A note changed
// between the read and the write is written, as any write is.
func (s *Store) Put(ctx context.Context, w mem.Write) (mem.Result, error) {
	scope, err := s.scopeOfRef(ctx, w.Ref)
	if err != nil {
		return mem.Result{}, err
	}
	if w.Call, err = s.sealedCall(ctx, scope, w.Call); err != nil {
		return mem.Result{}, err
	}
	key := w.Ref.Key
	ref, flagged, err := s.storedRef(ctx, w.Ref)
	if err != nil {
		return mem.Result{}, err
	}
	w.Ref = ref
	// a flagged key's note holds its key in its description: both are the
	// text the write is compared by and sealed as
	envelope := func(desc string) (string, error) {
		if !flagged {
			return desc, nil
		}
		b, err := json.Marshal(keyEnvelope{Key: key, Description: desc})
		return string(b), err
	}
	cur, ok, err := s.Store.Get(ctx, w.Ref)
	if err != nil {
		return mem.Result{}, err
	}
	if ok {
		plain, err := s.open(ctx, scope, cur)
		if err != nil {
			return mem.Result{}, err
		}
		if plain.Text == w.Text && plain.Description == w.Description {
			w.Description, w.Text = cur.Description, cur.Text
			return s.put(ctx, scope, w, key)
		}
	}
	if w.Description, err = envelope(w.Description); err != nil {
		return mem.Result{}, err
	}
	if w.Description, err = s.m.Seal(ctx, scope, ClassDescription, w.Description); err != nil {
		return mem.Result{}, err
	}
	if w.Text, err = s.m.Seal(ctx, scope, ClassBody, w.Text); err != nil {
		return mem.Result{}, err
	}
	return s.put(ctx, scope, w, key)
}

func (s *Store) put(ctx context.Context, scope domain.ScopeKey, w mem.Write, key string) (mem.Result, error) {
	r, err := s.Store.Put(ctx, w)
	if err != nil {
		return r, err
	}
	if r.Key == w.Ref.Key {
		r.Key = key
	}
	return s.openResult(ctx, scope, r)
}

// Get opens the note.
func (s *Store) Get(ctx context.Context, ref mem.Ref) (mem.Note, bool, error) {
	n, ok, err := s.Store.Get(ctx, ref)
	if err == nil && !ok {
		// the note a flagged key is kept under, whatever the detector says now
		var form string
		if form, err = s.formOf(ctx, ref.App, ref.Key); err == nil && form != "" {
			ref.Key = form
			n, ok, err = s.Store.Get(ctx, ref)
		}
	}
	if err != nil || !ok {
		return n, ok, err
	}
	scope, err := s.scopeOfRef(ctx, n.Ref())
	if err != nil {
		return mem.Note{}, false, err
	}
	n, err = s.open(ctx, scope, n)
	return n, err == nil, err
}

// List opens every note the filter admits. A session's scope is read from
// its row once for the call, never kept past it.
func (s *Store) List(ctx context.Context, f mem.Filter) ([]mem.Note, error) {
	notes, err := s.Store.List(ctx, f)
	if err != nil {
		return nil, err
	}
	if form, err := s.formOf(ctx, f.App, f.Key); err != nil {
		return nil, err
	} else if form != "" {
		// a key is one note stored under its text or under its digest form
		g := f
		g.Key = form
		more, err := s.Store.List(ctx, g)
		if err != nil {
			return nil, err
		}
		notes = append(notes, more...)
	}
	scopes := map[string]domain.ScopeKey{}
	out := make([]mem.Note, len(notes))
	for i, n := range notes {
		scope, ok := scopes[n.Session]
		if !ok || n.Session == "" {
			if scope, err = s.scopeOfRef(ctx, n.Ref()); err != nil {
				return nil, err
			}
			scopes[n.Session] = scope
		}
		if out[i], err = s.open(ctx, scope, n); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// CopySession copies the notes' sealed text as it stands, which opens under
// the destination only where the destination's content is sealed under the
// source's scope: a fork's is. Two sessions of different scopes are refused
// (conflict.content_scope), never copied unreadable.
func (s *Store) CopySession(ctx context.Context, app, from, to string, owners map[string]string, asOf time.Time) error {
	a, err := s.m.SessionScope(ctx, from)
	if err != nil {
		return err
	}
	b, err := s.m.SessionScope(ctx, to)
	if err != nil {
		return err
	}
	if a != b {
		return domain.New(domain.CodeContentScopeMismatch, "the notes of session "+from+" are sealed under "+string(a)+" and cannot be copied to session "+to+", whose content is sealed under "+string(b))
	}
	return s.Store.CopySession(ctx, app, from, to, owners, asOf)
}
