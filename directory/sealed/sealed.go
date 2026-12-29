// Package sealed is the content codec over the directory's store
// (docs/2026-12-26-design-content-encryption.md §14, wave C9): an identity's
// display name and attributes are personal data, sealed under the
// environment's scope (the directory is not placed and has no partition, so
// it has no finer key). The subject, the audience, the dates, the
// generation and an invite's code hash stay clear: they are the sign-in's
// keys, and are in tokens and logs by design. Attributes are read by their
// roles in Go after the read, never by the store.
//
// The class does not name the subject: the store keeps an invite by the
// hash of its code and a redeem names no subject, so a name could not be
// sealed under one; a writer to the database who moves a sealed name from
// one row to another is the attack the brief leaves out (§1). The
// attributes are sealed whole, as the one key "$enc" of the stored object.
// A plain value where a sealed one belongs is internal.content_unsealed: a
// sealed node fails closed.
//
// It imports domain and directory and nothing else; the root wires it over
// the store it opens, where the node seals.
package sealed

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"time"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
)

// ClassName and ClassAttributes are the classes a name and the attributes
// are sealed under.
const (
	ClassName       = "directory.pii.name"
	ClassAttributes = "directory.pii.attributes"
)

// EncKey is the one attribute key of a sealed set.
const EncKey = "$enc"

// Store is a directory.Store whose identities' names and attributes pass
// through a codec.
type Store struct {
	inner  directory.Store
	cipher domain.ContentCipher
}

var _ directory.Store = (*Store)(nil)

// Wrap puts the codec over inner.
func Wrap(inner directory.Store, c domain.ContentCipher) *Store {
	return &Store{inner: inner, cipher: c}
}

// Unwrap is the store the codec sits over.
func (s *Store) Unwrap() directory.Store { return s.inner }

func (s *Store) sealName(ctx context.Context, subject, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	return s.cipher.Seal(ctx, domain.EnvScope(), ClassName, []byte(name))
}

func (s *Store) openName(ctx context.Context, subject, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	b, err := s.cipher.Open(ctx, domain.EnvScope(), ClassName, name)
	return string(b), err
}

func (s *Store) sealAttrs(ctx context.Context, subject string, attrs map[string]string) (map[string]string, error) {
	if len(attrs) == 0 {
		return attrs, nil
	}
	raw, err := json.Marshal(attrs)
	if err != nil {
		return nil, domain.Internal("directory: attributes not encoded", err)
	}
	text, err := s.cipher.Seal(ctx, domain.EnvScope(), ClassAttributes, raw)
	if err != nil {
		return nil, err
	}
	return map[string]string{EncKey: text}, nil
}

func (s *Store) openAttrs(ctx context.Context, subject string, attrs map[string]string) (map[string]string, error) {
	if len(attrs) == 0 {
		return attrs, nil
	}
	text, ok := attrs[EncKey]
	if !ok || len(attrs) != 1 {
		return nil, domain.New(domain.CodeContentUnsealed, "an identity's attributes are not sealed where this node seals them")
	}
	raw, err := s.cipher.Open(ctx, domain.EnvScope(), ClassAttributes, text)
	if err != nil {
		return nil, err
	}
	var out map[string]string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, domain.Internal("directory: sealed attributes do not decode", err)
	}
	return out, nil
}

func (s *Store) sealIdentity(ctx context.Context, m directory.ManagedIdentity) (directory.ManagedIdentity, error) {
	var err error
	if m.Name, err = s.sealName(ctx, m.Subject, m.Name); err != nil {
		return m, err
	}
	m.Attributes, err = s.sealAttrs(ctx, m.Subject, m.Attributes)
	return m, err
}

func (s *Store) openIdentity(ctx context.Context, m directory.ManagedIdentity) (directory.ManagedIdentity, error) {
	var err error
	if m.Name, err = s.openName(ctx, m.Subject, m.Name); err != nil {
		return m, err
	}
	m.Attributes, err = s.openAttrs(ctx, m.Subject, m.Attributes)
	return m, err
}

// PutIdentity implements directory.Store.
func (s *Store) PutIdentity(ctx context.Context, m directory.ManagedIdentity) error {
	m.Attributes = maps.Clone(m.Attributes)
	m, err := s.sealIdentity(ctx, m)
	if err != nil {
		return err
	}
	return s.inner.PutIdentity(ctx, m)
}

// GetIdentity implements directory.Store.
func (s *Store) GetIdentity(ctx context.Context, subject string) (directory.ManagedIdentity, error) {
	m, err := s.inner.GetIdentity(ctx, subject)
	if err != nil {
		return m, err
	}
	return s.openIdentity(ctx, m)
}

// ListIdentities implements directory.Store.
func (s *Store) ListIdentities(ctx context.Context) ([]directory.ManagedIdentity, error) {
	ms, err := s.inner.ListIdentities(ctx)
	if err != nil {
		return nil, err
	}
	for i := range ms {
		if ms[i], err = s.openIdentity(ctx, ms[i]); err != nil {
			return nil, err
		}
	}
	return ms, nil
}

// RevokeIdentity implements directory.Store.
func (s *Store) RevokeIdentity(ctx context.Context, subject string, now time.Time) (directory.ManagedIdentity, error) {
	m, err := s.inner.RevokeIdentity(ctx, subject, now)
	if err != nil {
		return m, err
	}
	return s.openIdentity(ctx, m)
}

// PutInvite implements directory.Store. The invite's name and attributes
// are sealed under the class of its subject, so the copy the store makes
// into the identity row opens there.
func (s *Store) PutInvite(ctx context.Context, inv directory.Invite, now time.Time) error {
	var err error
	if inv.Name, err = s.sealName(ctx, inv.Subject, inv.Name); err != nil {
		return err
	}
	if inv.Attributes, err = s.sealAttrs(ctx, inv.Subject, inv.Attributes); err != nil {
		return err
	}
	return s.inner.PutInvite(ctx, inv, now)
}

// RedeemInvite implements directory.Store. The name the redeemer picks is
// checked as plaintext here, then sealed; the identity comes back opened.
func (s *Store) RedeemInvite(ctx context.Context, code, name string, now time.Time) (directory.ManagedIdentity, error) {
	name = strings.TrimSpace(name)
	if name != "" {
		if err := directory.ValidateIdentityName(name); err != nil {
			return directory.ManagedIdentity{}, err
		}
	}
	sealedName, err := s.sealName(ctx, "", name)
	if err != nil {
		return directory.ManagedIdentity{}, err
	}
	m, err := s.inner.RedeemInvite(ctx, code, sealedName, now)
	if err != nil {
		return m, err
	}
	return s.openIdentity(ctx, m)
}
