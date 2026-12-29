package domain

import (
	"context"
	"encoding/binary"
)

// What a module's content codec needs, so each module's sealed decorator
// (module/<name>/sealed, docs/2026-12-26-design-content-encryption.md §9,
// wave C7) is a few lines of its own columns and none of the cipher's
// plumbing. A module's rows name their session, partition or app, never a
// key: the scope is derived here, from the session row (a session's
// ContentScope, read at each call and never cached: §3.3) or from the
// partition or app the row carries, and a value sealed under another scope
// than the row's is internal.content_scope when it is read.

// SessionReader is the session row a module's codec reads for the scope of
// a session's content; the root hands it the kernel's own store (the row's
// scope fields are clear, so the unsealed store answers).
type SessionReader interface {
	GetSession(ctx context.Context, id string) (Session, error)
}

// ModuleSealer seals and opens the text columns of a module's rows. The
// zero value seals nothing and must not be used; the root builds one only
// on a node that seals.
type ModuleSealer struct {
	Cipher   ContentCipher
	Sessions SessionReader
}

// SessionScope is the scope the content of session is sealed under:
// ContentScope of its row.
func (m ModuleSealer) SessionScope(ctx context.Context, session string) (ScopeKey, error) {
	s, err := m.Sessions.GetSession(ctx, session)
	if err != nil {
		return "", err
	}
	return ContentScope(s), nil
}

// RowScope is the scope of a module row that names a session, else a
// partition, else only its app (a row of the app's own): the session's
// content scope, the partition's, or the app's.
func (m ModuleSealer) RowScope(ctx context.Context, app, partition, session string) (ScopeKey, error) {
	switch {
	case session != "":
		return m.SessionScope(ctx, session)
	case partition != "":
		return PartitionScope(app, partition), nil
	}
	return AppScope(app), nil
}

// Seal is plain sealed under scope and class, "" staying "" (a column with
// no text holds nothing to protect, and a reader of it needs no key).
func (m ModuleSealer) Seal(ctx context.Context, scope ScopeKey, class, plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	return m.Cipher.Seal(ctx, scope, class, []byte(plain))
}

// Open is the text a sealed value holds, "" staying "". A text that is not
// in the sealed form is internal.content_unsealed (a plain value where a
// sealed one is required: a sealed node never returns it as content).
func (m ModuleSealer) Open(ctx context.Context, scope ScopeKey, class, sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	if !IsSealed(sealed) {
		return "", New(CodeContentUnsealed, "a stored "+class+" is not sealed on a node that seals its content")
	}
	b, err := m.Cipher.Open(ctx, scope, class, sealed)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Digest is the keyed digest, under scope, of the parts taken together (each
// length-prefixed, so ("ab","c") and ("a","bc") differ): what a store
// compares where it must tell two plaintexts equal without reading them. It
// is a function of the scope: never compare digests across scopes.
func (m ModuleSealer) Digest(ctx context.Context, scope ScopeKey, parts ...string) (string, error) {
	var buf []byte
	for _, p := range parts {
		buf = binary.AppendUvarint(buf, uint64(len(p)))
		buf = append(buf, p...)
	}
	return m.Cipher.Digest(ctx, scope, buf)
}
