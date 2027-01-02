// Package artifact is the content codec over the blob store
// (docs/2026-12-26-design-content-encryption.md §11, wave C5): a decorator
// over a domain.ArtifactStore that seals every blob with the chunked AEAD
// (domain.ContentCipher.SealStream) under the scope its home is placed on
// (HomeScopes), with the blob's class and ref as associated data, and opens
// it on every read, a ranged one too (only the segments a range spans are
// decrypted, and only those are read from the store beneath).
//
// What the store beneath holds is the sealed stream under the plaintext's
// ref (PutNamed), the record's Bytes the plaintext's length, its mime and
// creator in clear and its description sealed in place. A blob in a home
// the placement calls clear (an app's package tarballs) is stored as it is.
// A sealed store fails closed: a blob that is not a sealed stream is
// internal.content_unsealed, never returned as it is.
//
// Copy inside one scope copies the sealed bytes inside the store (a fork's
// case, the quality case-keeping's); across scopes it is refused, since a
// ref is the keyed digest under its own scope. An upload may be sealed under
// its uploader's participant scope (PutUnder, the app's uploads.seal_under):
// the stream names its scope, a read tries the home's scope, then the
// creator's participant scope in the home's app, and a participant whose key
// was destroyed answers not_found.cipher_key, which the attachment read maps
// to "file removed".
//
// It imports domain only. The root wires it over the store it opens.
package artifact

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Classes the blobs and their descriptions are sealed under (bound into the
// seal with the scope and the key's version).
const (
	// ClassBlob is every blob's class; the ref is bound in beside it.
	ClassBlob = "artifact.blob"
	// ClassDescription is a blob's description; the ref is appended, so a
	// description moved to another blob does not open.
	ClassDescription = "artifact.description"
)

// headSize is what the first ranged read of a blob fetches: the stream's
// header (a key id and a few bytes), so opening it costs one request for
// its head and one for its last segment.
const headSize = 1024

// Store is a domain.ArtifactStore whose blobs are sealed.
type Store struct {
	inner  domain.ArtifactStore
	cipher domain.ContentCipher
	scopes Scopes
}

var (
	_ domain.ArtifactStore  = (*Store)(nil)
	_ domain.ArtifactSealer = (*Store)(nil)
)

// Seal puts the sealing codec over inner: blobs are sealed under cipher in
// the scope scopes places their home on.
func Seal(inner domain.ArtifactStore, cipher domain.ContentCipher, scopes Scopes) *Store {
	return &Store{inner: inner, cipher: cipher, scopes: scopes}
}

// Unwrap is the store the codec sits over.
func (s *Store) Unwrap() domain.ArtifactStore { return s.inner }

func descriptionClass(ref string) string { return ClassDescription + "/" + ref }

func sealedHere(home string, scope domain.ScopeKey) *domain.Error {
	return domain.Conflict("conflict.content_scope", "the blob is sealed under "+string(scope)+", which "+home+" does not take")
}

// permitted is whether a blob of home (placed on homeScope) may be sealed
// under scope: its own, or a participant's of the same app.
func permitted(scope, homeScope domain.ScopeKey) bool {
	if scope == homeScope {
		return true
	}
	return scope.Valid() && scope.Kind() == domain.ScopeParticipant && scope.App() == homeScope.App()
}

// ---- reads ------------------------------------------------------------------

// ranger is a stored blob read by range: an io.ReaderAt over the store's
// GetRange, with the first bytes (the header) kept from the first read.
type ranger struct {
	ctx   context.Context
	inner domain.ArtifactStore
	home  string
	ref   string
	rec   domain.Artifact
	total int64
	head  []byte
}

func newRanger(ctx context.Context, inner domain.ArtifactStore, home, ref string) (*ranger, error) {
	r, err := inner.GetRange(ctx, home, ref, 0, headSize)
	if err != nil {
		return nil, err
	}
	return &ranger{ctx: ctx, inner: inner, home: home, ref: ref, rec: r.Artifact, total: r.Total, head: r.Data}, nil
}

func (r *ranger) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, domain.Invalid("a negative offset")
	}
	if off >= r.total {
		return 0, io.EOF
	}
	if end := off + int64(len(p)); end <= int64(len(r.head)) {
		return copy(p, r.head[off:end]), nil
	}
	g, err := r.inner.GetRange(r.ctx, r.home, r.ref, off, int64(len(p)))
	if err != nil {
		return 0, err
	}
	n := copy(p, g.Data)
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// openStream opens a stored blob's stream: under the home's scope, else,
// where the stream names another, under its creator's participant scope in
// the home's app (an upload sealed under the uploader's key).
func (s *Store) openStream(ctx context.Context, homeScope domain.ScopeKey, rec domain.Artifact, src io.ReaderAt, size int64) (domain.ContentReader, error) {
	rd, err := s.cipher.OpenAt(ctx, homeScope, ClassBlob, rec.Ref, src, size)
	if err == nil || !domain.HasCode(err, domain.CodeContentScope) {
		return rd, err
	}
	if rec.CreatedBy == "" || homeScope.App() == "" {
		return nil, err
	}
	ps := domain.ParticipantScope(homeScope.App(), rec.CreatedBy)
	if !ps.Valid() {
		return nil, err
	}
	rd, perr := s.cipher.OpenAt(ctx, ps, ClassBlob, rec.Ref, src, size)
	if perr != nil && domain.HasCode(perr, domain.CodeContentScope) {
		return nil, err // sealed under neither: the first answer says whose it is not
	}
	return rd, perr
}

// openDescription is the record with its description opened (it is sealed
// under the home's scope, whoever sealed the blob).
func (s *Store) openDescription(ctx context.Context, scope domain.ScopeKey, rec domain.Artifact) (domain.Artifact, error) {
	if rec.Description == "" {
		return rec, nil
	}
	if !domain.IsSealed(rec.Description) {
		return domain.Artifact{}, domain.New(domain.CodeContentUnsealed, "a description that is not sealed in a sealed store: "+rec.Ref)
	}
	b, err := s.cipher.Open(ctx, scope, descriptionClass(rec.Ref), rec.Description)
	if err != nil {
		return domain.Artifact{}, err
	}
	rec.Description = string(b)
	return rec, nil
}

// Get reads and opens the blob.
func (s *Store) Get(ctx context.Context, home, ref string) (domain.Artifact, []byte, error) {
	rec, data, err := s.inner.Get(ctx, home, ref)
	if err != nil {
		return domain.Artifact{}, nil, err
	}
	scope, sealed, err := s.scopes.ScopeOf(ctx, home)
	if err != nil || !sealed {
		return rec, data, err
	}
	rd, err := s.openStream(ctx, scope, rec, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return domain.Artifact{}, nil, err
	}
	if rd.Size() != rec.Bytes {
		return domain.Artifact{}, nil, domain.New(domain.CodeContentOpen, "a blob's length is not the length its record states: "+ref)
	}
	plain := make([]byte, rd.Size())
	if n, err := rd.ReadAt(plain, 0); err != nil && !(errors.Is(err, io.EOF) && n == len(plain)) {
		return domain.Artifact{}, nil, err
	}
	if rec, err = s.openDescription(ctx, scope, rec); err != nil {
		return domain.Artifact{}, nil, err
	}
	return rec, plain, nil
}

// GetRange decrypts only the segments the range spans.
func (s *Store) GetRange(ctx context.Context, home, ref string, off, n int64) (domain.ArtifactRange, error) {
	if err := domain.ValidateArtifactRange(off, n); err != nil {
		return domain.ArtifactRange{}, err
	}
	src, err := newRanger(ctx, s.inner, home, ref)
	if err != nil {
		return domain.ArtifactRange{}, err
	}
	scope, sealed, err := s.scopes.ScopeOf(ctx, home)
	if err != nil {
		return domain.ArtifactRange{}, err
	}
	if !sealed {
		return s.inner.GetRange(ctx, home, ref, off, n)
	}
	rd, err := s.openStream(ctx, scope, src.rec, src, src.total)
	if err != nil {
		return domain.ArtifactRange{}, err
	}
	rec, err := s.openDescription(ctx, scope, src.rec)
	if err != nil {
		return domain.ArtifactRange{}, err
	}
	out := domain.ArtifactRange{Artifact: rec, Total: rd.Size()}
	if off >= rd.Size() || n == 0 {
		return out, nil
	}
	if left := rd.Size() - off; n > left {
		n = left
	}
	buf := make([]byte, n)
	if got, err := rd.ReadAt(buf, off); err != nil && !(errors.Is(err, io.EOF) && got == len(buf)) {
		return domain.ArtifactRange{}, err
	}
	out.Data = buf
	return out, nil
}

// Stat is the record with its description opened; no blob is read.
func (s *Store) Stat(ctx context.Context, home, ref string) (domain.Artifact, error) {
	rec, err := s.inner.Stat(ctx, home, ref)
	if err != nil || rec.Description == "" {
		return rec, err
	}
	scope, sealed, err := s.scopes.ScopeOf(ctx, home)
	if err != nil || !sealed {
		return rec, err
	}
	return s.openDescription(ctx, scope, rec)
}

// List is the home's records with their descriptions opened.
func (s *Store) List(ctx context.Context, home string) ([]domain.Artifact, error) {
	out, err := s.inner.List(ctx, home)
	if err != nil || len(out) == 0 {
		return out, err
	}
	scope, sealed, err := s.scopes.ScopeOf(ctx, home)
	if err != nil || !sealed {
		return out, err
	}
	for i := range out {
		if out[i], err = s.openDescription(ctx, scope, out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ---- writes -----------------------------------------------------------------

// Put seals the blob under its home's scope and stores it under the ref of
// its plaintext: "art_" and the keyed digest under the scope it is sealed
// under (RefOf), so two scopes hold one document under two refs and the
// name of an object says nothing to a holder of the file. The same bytes
// put again in the scope return the stored artifact and store nothing.
func (s *Store) Put(ctx context.Context, home, mime string, data []byte, createdBy string, now time.Time) (domain.Artifact, error) {
	if err := domain.ValidateArtifactPut(home, mime, data); err != nil {
		return domain.Artifact{}, err
	}
	scope, sealed, err := s.scopes.ScopeOf(ctx, home)
	if err != nil {
		return domain.Artifact{}, err
	}
	if !sealed {
		return s.inner.Put(ctx, home, mime, data, createdBy, now)
	}
	return s.put(ctx, scope, scope, home, mime, data, createdBy, now)
}

// PutUnder is Put sealed under scope: the home's own or a participant's of
// its app (domain.ArtifactSealer).
func (s *Store) PutUnder(ctx context.Context, scope domain.ScopeKey, home, mime string, data []byte, createdBy string, now time.Time) (domain.Artifact, error) {
	if err := domain.ValidateArtifactPut(home, mime, data); err != nil {
		return domain.Artifact{}, err
	}
	homeScope, sealed, err := s.scopes.ScopeOf(ctx, home)
	if err != nil {
		return domain.Artifact{}, err
	}
	if !sealed || !permitted(scope, homeScope) {
		return domain.Artifact{}, domain.New(domain.CodeContentScope, "a blob of "+home+" is not sealed under "+string(scope))
	}
	return s.put(ctx, scope, homeScope, home, mime, data, createdBy, now)
}

// stated is the scope of a session home whose row may not be written yet,
// the caller's word for it: the row decides where there is one, and a scope
// that is not the row's is refused. A home that is no session's has its own
// placement and takes no stated scope.
func (s *Store) stated(ctx context.Context, home string, scope domain.ScopeKey) (domain.ScopeKey, error) {
	got, sealed, err := s.scopes.ScopeOf(ctx, home)
	switch {
	case err == nil && sealed && got != scope:
		return "", sealedHere(home, scope)
	case err == nil && !sealed:
		return "", domain.New(domain.CodeContentScope, "the home "+home+" is not sealed: it takes no stated scope")
	case err == nil:
		return got, nil
	case domain.HasCode(err, "not_found.session") && !strings.Contains(home, "~") && scope.Valid():
		return scope, nil
	}
	return "", err
}

// PutIn is Put into a session home whose row is not written yet, sealed
// under the scope the caller states for it (domain.ArtifactSealer).
func (s *Store) PutIn(ctx context.Context, scope domain.ScopeKey, home, mime string, data []byte, createdBy string, now time.Time) (domain.Artifact, error) {
	if err := domain.ValidateArtifactPut(home, mime, data); err != nil {
		return domain.Artifact{}, err
	}
	homeScope, err := s.stated(ctx, home, scope)
	if err != nil {
		return domain.Artifact{}, err
	}
	return s.put(ctx, homeScope, homeScope, home, mime, data, createdBy, now)
}

// RefOf is the ref of data sealed under scope: "art_" and its keyed digest.
func (s *Store) RefOf(ctx context.Context, scope domain.ScopeKey, data []byte) (string, error) {
	d, err := s.cipher.Digest(ctx, scope, data)
	if err != nil {
		return "", err
	}
	return "art_" + d, nil
}

func (s *Store) put(ctx context.Context, scope, homeScope domain.ScopeKey, home, mime string, data []byte, createdBy string, now time.Time) (domain.Artifact, error) {
	ref, err := s.RefOf(ctx, scope, data)
	if err != nil {
		return domain.Artifact{}, err
	}
	switch rec, err := s.inner.Stat(ctx, home, ref); {
	case err == nil:
		// the same plaintext in the same scope is stored: its record is kept
		return s.openDescription(ctx, homeScope, rec)
	case !domain.HasCode(err, "not_found"):
		return domain.Artifact{}, err
	}
	return s.store(ctx, scope, homeScope, domain.Artifact{Ref: ref, SessionID: home, Mime: mime, Bytes: int64(len(data)), CreatedBy: createdBy, CreatedAt: now}, data)
}

// store seals data under scope and writes it as a, whose ref the caller
// has made sure is data's.
func (s *Store) store(ctx context.Context, scope, homeScope domain.ScopeKey, a domain.Artifact, data []byte) (domain.Artifact, error) {
	var buf bytes.Buffer
	if err := s.cipher.SealStream(ctx, scope, ClassBlob, a.Ref, bytes.NewReader(data), &buf); err != nil {
		return domain.Artifact{}, err
	}
	rec, err := s.inner.PutNamed(ctx, a, buf.Bytes())
	if err != nil {
		return domain.Artifact{}, err
	}
	return s.openDescription(ctx, homeScope, rec)
}

// PutNamed stores data under the artifact's ref as a caller that computed
// the ref would have it, but only when the ref is the one the store itself
// would name the data by (RefOf under the home's scope): a sealing store
// never trusts a caller's ref (conflict.content_ref). a.Bytes is the
// plaintext's length.
func (s *Store) PutNamed(ctx context.Context, a domain.Artifact, data []byte) (domain.Artifact, error) {
	if err := domain.ValidateArtifactNamed(a, data); err != nil {
		return domain.Artifact{}, err
	}
	scope, sealed, err := s.scopes.ScopeOf(ctx, a.SessionID)
	if err != nil {
		return domain.Artifact{}, err
	}
	if !sealed {
		return s.inner.PutNamed(ctx, a, data)
	}
	if a.Bytes == 0 {
		a.Bytes = int64(len(data))
	}
	if a.Bytes != int64(len(data)) {
		return domain.Artifact{}, domain.Invalid("invalid artifact", domain.FieldDetail("bytes", "mismatch", "a sealed store is handed the plaintext: its length is the record's"))
	}
	want, err := s.RefOf(ctx, scope, data)
	if err != nil {
		return domain.Artifact{}, err
	}
	if a.Ref != want {
		return domain.Artifact{}, domain.Conflict(domain.CodeContentRef, "the ref "+a.Ref+" is not the one a sealed store names these bytes by in "+a.SessionID+": put them with Put, which names them")
	}
	if a.Description != "" {
		if a.Description, err = s.cipher.Seal(ctx, scope, descriptionClass(a.Ref), []byte(a.Description)); err != nil {
			return domain.Artifact{}, err
		}
	}
	return s.store(ctx, scope, scope, a, data)
}

// SetDescription seals the description in place.
func (s *Store) SetDescription(ctx context.Context, home, ref, description string) error {
	scope, sealed, err := s.scopes.ScopeOf(ctx, home)
	if err != nil {
		return err
	}
	if !sealed || description == "" {
		return s.inner.SetDescription(ctx, home, ref, description)
	}
	d, err := s.cipher.Seal(ctx, scope, descriptionClass(ref), []byte(description))
	if err != nil {
		return err
	}
	return s.inner.SetDescription(ctx, home, ref, d)
}

// Copy copies the sealed bytes inside the store when both homes are placed
// on one scope (the blob's seal names no home). Across scopes it is
// refused: the ref, a digest keyed per scope, would change. A copy between
// a home that seals and one that does not is refused too.
func (s *Store) Copy(ctx context.Context, from, to, ref string) error {
	if err := domain.ValidateArtifactCopy(from, to); err != nil {
		return err
	}
	ts, tSealed, err := s.scopes.ScopeOf(ctx, to)
	if err != nil {
		return err
	}
	return s.copy(ctx, from, to, ref, ts, tSealed)
}

// CopyIn is Copy into a session home whose row is not written yet
// (domain.ArtifactSealer).
func (s *Store) CopyIn(ctx context.Context, scope domain.ScopeKey, from, to, ref string) error {
	if err := domain.ValidateArtifactCopy(from, to); err != nil {
		return err
	}
	ts, err := s.stated(ctx, to, scope)
	if err != nil {
		return err
	}
	return s.copy(ctx, from, to, ref, ts, true)
}

func (s *Store) copy(ctx context.Context, from, to, ref string, ts domain.ScopeKey, tSealed bool) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("artifact copy canceled", err)
	}
	fs, fSealed, err := s.scopes.ScopeOf(ctx, from)
	if err != nil {
		return err
	}
	switch {
	case fSealed != tSealed:
		return domain.Conflict("conflict.content_scope", "a blob is not copied between "+from+" and "+to+": one is sealed and the other is not")
	case !fSealed || fs == ts:
		return s.inner.Copy(ctx, from, to, ref)
	}
	// a ref is the keyed digest under its own scope: the destination's
	// scope would name these bytes differently, so a copy that keeps the
	// ref cannot be made. The caller reads and Puts, and takes the new ref.
	if _, err := s.inner.Stat(ctx, from, ref); err != nil {
		return err
	}
	return domain.Conflict("conflict.content_scope", "a blob is not copied from "+from+" (sealed under "+string(fs)+") to "+to+" ("+string(ts)+"): its ref is the keyed digest under its own scope; read it and Put it in the destination")
}

// Offer is a flag on the record: it touches no content and passes through.
func (s *Store) Offer(ctx context.Context, home, ref string) error {
	return s.inner.Offer(ctx, home, ref)
}

// Delete and DeleteSession touch no content: they pass through.
func (s *Store) Delete(ctx context.Context, home, ref string) (bool, error) {
	return s.inner.Delete(ctx, home, ref)
}

func (s *Store) DeleteSession(ctx context.Context, home string) (int, error) {
	return s.inner.DeleteSession(ctx, home)
}
