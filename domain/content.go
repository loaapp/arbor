package domain

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"strconv"
	"strings"
	"time"
)

// Content encryption's seam (docs/2026-12-26-design-content-encryption.md,
// wave C1): the interfaces a deployment replaces (a KMS behind KeySource,
// or a whole cipher behind ContentCipher), the sealed text's
// self-describing form and the scope a session's content is sealed under.
// Nothing seals yet: the decorators over the stores are later waves.

// Codes of the content seam.
const (
	// CodeCipherUnavailable is a key service that cannot be reached (down,
	// timed out, a done context): retryable, never internal.
	CodeCipherUnavailable = "unavailable.cipher_key"
	// CodeContentUnsealed refuses a value that is not in the sealed form
	// where only a sealed value is admitted (a sealed store fails closed).
	CodeContentUnsealed = "internal.content_unsealed"
	// CodeContentFormat refuses a sealed value that is malformed.
	CodeContentFormat = "internal.content_format"
	// CodeContentOpen refuses a value that does not open: a tampered byte,
	// another class's or another cipher's seal.
	CodeContentOpen = "internal.content_open"
	// CodeContentScope refuses a sealed value whose scope is not the
	// scope the row it sits in carries.
	CodeContentScope = "internal.content_scope"
	// CodeContentHome refuses a blob home no scope is placed on: a home
	// the sealing blob store does not know the kind of (it never guesses
	// a key).
	CodeContentHome = "internal.content_home"
	// CodeContentMode is a database opened by a node of the other content
	// mode than the one that made it (sealed, plain): the database is
	// deleted, never converted. A sibling of conflict.schema_outdated.
	CodeContentMode = "conflict.content_mode"
	// CodeContentRef refuses a blob put under a ref that is not the keyed
	// digest of its plaintext under its home's scope: a sealing store
	// names what it holds, a caller's computation is never trusted.
	CodeContentRef = "conflict.content_ref"
)

// ContentUnreadable says err is a sealed value that does not open: its scope's
// key is destroyed (not_found.cipher_key, which a "not found" test must never
// mistake for a row that is gone), or it is malformed, tampered, another
// class's or another scope's, or plain where a sealed one belongs. A key
// service that cannot be reached is not (unavailable.cipher_key: retry).
func ContentUnreadable(err error) bool {
	for _, c := range []string{CodeCipherKey, CodeContentOpen, CodeContentScope, CodeContentFormat, CodeContentUnsealed} {
		if HasCode(err, c) {
			return true
		}
	}
	return false
}

// IsGone says err is a row or blob that is not there: a not_found that is
// not a destroyed key (ContentUnreadable), which is there and cannot be read.
func IsGone(err error) bool {
	return HasCode(err, "not_found") && !HasCode(err, CodeCipherKey)
}

// The two modes of a node's content, as the content-mode record keeps them.
const (
	ContentModePlain  = "plain"
	ContentModeSealed = "sealed"
)

// NodeContentModeName is the node record that keeps the environment's
// content mode (ContentModePlain or ContentModeSealed), put once by the
// first node to open the database.
const NodeContentModeName = "content-mode"

// ContentModeMismatch is the refusal of a database made in another mode
// than this node's. Not retryable: the database is deleted.
func ContentModeMismatch(database, has, node string) *Error {
	return Conflict(CodeContentMode,
		"this database holds "+has+" content and this node runs "+node+"; delete the database or start the node in the "+has+" mode (database: "+database+")").
		WithRetryable(false)
}

// Key purposes a subkey of a data key is derived for. A digest is not one:
// its key is a lineage of its own (DigestKey).
const PurposeStream = "stream"

// DigestKey is a scope's digest key at a generation: 32 random bytes, a
// lineage apart from the data key's versions (decision D15). A keyed digest
// names a blob, a ref and a state hash, so it must not move when the data
// key rotates: the digest key is replaced only by a full re-hash (the
// recrypt command), which makes the next generation, and is destroyed with
// its scope.
type DigestKey struct {
	ID         string // "<scope>#d<n>"
	Generation int
	Key        []byte
	// Expires is how long the holder may keep it before asking again.
	Expires time.Time
}

// DigestKeyIDOf is the id of a scope's digest key at a generation.
func DigestKeyIDOf(scope ScopeKey, generation int) string {
	return string(scope) + "#d" + strconv.Itoa(generation)
}

// DataKey is a scope's key at a version: 32 bytes of AES-256 key.
type DataKey struct {
	ID      string // "<scope>#v<n>"
	Version int
	Key     []byte
	// Expires is how long the holder may keep it before asking again (a
	// cache's bound); zero is the holder's default.
	Expires time.Time
}

// KeySource hands out the data keys a content cipher seals with: the
// common plug (a KMS, Vault, an HSM wraps keys; Arbor does the AES
// locally). Calls are cached by the cipher until a key's Expires, so a
// source that does a round trip per call is only called a constant number
// of times per scope per key lifetime.
type KeySource interface {
	// DataKey returns the scope's key at a version (0 = the current one),
	// made on first use. A destroyed or never-made version is
	// not_found.cipher_key; a source that cannot be reached is
	// unavailable.cipher_key.
	DataKey(ctx context.Context, scope ScopeKey, version int) (DataKey, error)
	// Subkey derives a purpose's key from the scope's key at a version
	// (HKDF, DeriveKey), so the digest and the stream keys differ from the
	// seal's. Version 0 is the current one. The scope's key must exist
	// (DataKey makes it on first use); a version not made is
	// not_found.cipher_key.
	Subkey(ctx context.Context, scope ScopeKey, version int, purpose string) ([]byte, error)
	// Rotate makes the scope's next version, the new current; the older
	// versions still open what they sealed. It never moves the digest key.
	Rotate(ctx context.Context, scope ScopeKey) (version int, err error)
	// DigestKey returns the scope's digest key at a generation (0 = the
	// current one), made on first use as generation 1: random, never
	// derived from the data key, never moved by Rotate. A destroyed or
	// never-made generation is not_found.cipher_key.
	DigestKey(ctx context.Context, scope ScopeKey, generation int) (DigestKey, error)
	// ReplaceDigestKey makes the scope's next digest generation, the new
	// current; the older stay readable so a full re-hash can compute both.
	// Only that re-hash (the recrypt command) calls it.
	ReplaceDigestKey(ctx context.Context, scope ScopeKey) (generation int, err error)
	// Destroy removes the scope's keys and those below it: erase is key
	// destruction.
	Destroyer
}

// Digester names a plaintext by a digest: a keyed one (HMAC-SHA-256 under
// the scope's digest key) on a sealed node, SHA-256 on a plain one. Equal
// plaintext in one scope has equal digests; nothing is equal across scopes
// on a sealed node. Every ArtifactStore ref and state hash is a Digester's
// answer, never a hash a caller computes.
type Digester interface {
	Digest(ctx context.Context, scope ScopeKey, data []byte) (string, error)
}

// PlainDigester is the unkeyed Digester: lowercase hex SHA-256, for a node
// that seals nothing.
type PlainDigester struct{}

var _ Digester = PlainDigester{}

// Digest implements Digester.
func (PlainDigester) Digest(ctx context.Context, _ ScopeKey, data []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", Unavailable("the digest was not made: context done", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// ContentReader reads the plaintext of a sealed stream by range.
type ContentReader interface {
	io.ReaderAt
	// Size is the plaintext's length.
	Size() int64
}

// ContentCipher seals and opens content: a value to text that names its
// own key, a blob as segments, and the keyed digest. class is the
// column's class ("kernel.body", "memory.note"), bound into the seal with
// the scope and the key's version. The built-in implementation
// (content/cipher) works over a KeySource; a deployment may replace the
// whole cipher.
type ContentCipher interface {
	Digester
	// Seal returns the sealed text of plaintext (SealedText form).
	Seal(ctx context.Context, scope ScopeKey, class string, plaintext []byte) (string, error)
	// Open returns what a sealed text holds. A text sealed under another
	// scope than scope is internal.content_scope, one that does not open
	// internal.content_open, a destroyed key not_found.cipher_key.
	Open(ctx context.Context, scope ScopeKey, class, sealed string) ([]byte, error)
	// SealStream seals plaintext as a stream of segments, bound to class
	// and ref (the blob's name), and writes it to sealed.
	SealStream(ctx context.Context, scope ScopeKey, class, ref string, plaintext io.Reader, sealed io.Writer) error
	// OpenAt opens a sealed stream of size bytes for reading by range. A
	// stream that was truncated, reordered or made for another ref is
	// refused here or at the read of the segment that shows it.
	OpenAt(ctx context.Context, scope ScopeKey, class, ref string, sealed io.ReaderAt, size int64) (ContentReader, error)
	Destroyer
}

// Algorithms of the sealed form. An embedder's cipher names itself with
// another letter.
const (
	AlgGCM    = "g" // AES-256-GCM with a random nonce
	AlgStream = "c" // the chunked stream, also AES-GCM
)

// SealedPrefix is the format version every sealed text starts with.
const SealedPrefix = "enc1"

// Sealed is a sealed text taken apart: enc1.<alg>.<keyid>.<data>. The key
// id is percent-encoded (every byte but letters, digits, '-' and '_'), the
// data base64url without padding, so neither holds a '.'.
type Sealed struct {
	Alg     string
	KeyID   string   // "<scope>#v<n>"
	Scope   ScopeKey // from KeyID
	Version int      // from KeyID
	Data    []byte   // nonce‖ciphertext‖tag
}

// KeyIDOf is the id of a scope's key at a version.
func KeyIDOf(scope ScopeKey, version int) string {
	return string(scope) + "#v" + strconv.Itoa(version)
}

// ParseKeyID splits a key id into its scope and version.
func ParseKeyID(id string) (ScopeKey, int, bool) {
	i := strings.LastIndex(id, "#v")
	if i <= 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(id[i+2:])
	if err != nil || n <= 0 {
		return "", 0, false
	}
	scope := ScopeKey(id[:i])
	return scope, n, scope.Valid()
}

// String is the sealed text.
func (s Sealed) String() string {
	id := escapeKeyID(s.KeyID)
	b := make([]byte, 0, len(SealedPrefix)+len(s.Alg)+len(id)+3+base64.RawURLEncoding.EncodedLen(len(s.Data)))
	b = append(b, SealedPrefix...)
	b = append(b, '.')
	b = append(b, s.Alg...)
	b = append(b, '.')
	b = append(b, id...)
	b = append(b, '.')
	b = base64.RawURLEncoding.AppendEncode(b, s.Data)
	return string(b)
}

// IsSealed reports whether text has the sealed form's prefix (it says
// nothing of whether it opens).
func IsSealed(text string) bool { return strings.HasPrefix(text, SealedPrefix+".") }

// ParseSealed reads a sealed text. Text that is not in the form is
// internal.content_unsealed (a plain value where a sealed one is
// required); a malformed sealed text is internal.content_format.
func ParseSealed(text string) (Sealed, error) {
	if !IsSealed(text) {
		return Sealed{}, New(CodeContentUnsealed, "a value that is not sealed where only a sealed value is admitted")
	}
	parts := strings.Split(text, ".")
	if len(parts) != 4 || parts[1] == "" {
		return Sealed{}, New(CodeContentFormat, "a sealed value is enc1.<alg>.<keyid>.<data>")
	}
	id, ok := unescapeKeyID(parts[2])
	if !ok {
		return Sealed{}, New(CodeContentFormat, "a sealed value's key id is not percent-encoded text")
	}
	scope, version, ok := ParseKeyID(id)
	if !ok {
		return Sealed{}, New(CodeContentFormat, "a sealed value's key id is not <scope>#v<n>")
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return Sealed{}, New(CodeContentFormat, "a sealed value's data is not base64url")
	}
	return Sealed{Alg: parts[1], KeyID: id, Scope: scope, Version: version, Data: data}, nil
}

const hexDigits = "0123456789ABCDEF"

func escapeKeyID(id string) string {
	var b strings.Builder
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[c>>4])
		b.WriteByte(hexDigits[c&15])
	}
	return b.String()
}

func unescapeKeyID(s string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '%' {
			b.WriteByte(c)
			continue
		}
		if i+2 >= len(s) {
			return "", false
		}
		n, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
		if err != nil {
			return "", false
		}
		b.WriteByte(byte(n))
		i += 2
	}
	return b.String(), true
}

// ContentScope is the scope a session's content is sealed under: an
// import's origin partition when it has one (destroying the origin's key
// shreds its imports too), else the session's partition, else its app.
// A fork and a successor keep their origin's app and partition, so they
// share its scope.
func ContentScope(s Session) ScopeKey {
	if s.OriginApp != "" {
		if s.OriginPartition != "" {
			return PartitionScope(s.OriginApp, s.OriginPartition)
		}
		return AppScope(s.OriginApp)
	}
	if s.Partition != "" {
		return PartitionScope(s.App, s.Partition)
	}
	return AppScope(s.App)
}

// DeriveKey is HKDF-SHA-256 (RFC 5869) of secret under salt and info, 32
// bytes: the one place Arbor derives a key from a key, for a subkey of a
// purpose and for the per-blob key of a stream.
func DeriveKey(secret, salt []byte, info string) ([]byte, error) {
	k, err := hkdf.Key(sha256.New, secret, salt, info, 32)
	if err != nil {
		return nil, Internal("a subkey was not derived", err)
	}
	return k, nil
}

// DeriveKeyN is DeriveKey for a length other than 32 (RFC 5869's vectors).
func DeriveKeyN(secret, salt []byte, info string, n int) ([]byte, error) {
	k, err := hkdf.Key(sha256.New, secret, salt, info, n)
	if err != nil {
		return nil, Internal("a subkey was not derived", err)
	}
	return k, nil
}

// SubkeyInfo is the HKDF info of a scope's purpose subkey.
func SubkeyInfo(scope ScopeKey, purpose string) string {
	return "arbor.subkey\x00" + string(scope) + "\x00" + purpose
}
