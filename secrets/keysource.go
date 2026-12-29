package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The envelope cipher as a content key source
// (docs/2026-12-26-design-content-encryption.md §13): the keys of its
// hierarchy handed to the content cipher, which seals locally.

// Subkey is the key of a purpose derived from the scope's key at a version
// (0 = the current): HKDF-SHA-256 of the key under the scope and the
// purpose (domain.DeriveKey), so the stream keys differ from the seal's
// and from each other. The digest key is not one of them (DigestKey).
func (c *EnvelopeCipher) Subkey(ctx context.Context, scope domain.ScopeKey, version int, purpose string) ([]byte, error) {
	k, err := c.keyAt(ctx, scope, version)
	if err != nil {
		return nil, err
	}
	return domain.DeriveKey(k.key, nil, domain.SubkeyInfo(scope, purpose))
}

// DataKey is the scope's key at a version (0 = the current, made on first
// use), valid until the cipher would read its record again (its TTL).
func (c *EnvelopeCipher) DataKey(ctx context.Context, scope domain.ScopeKey, version int) (domain.DataKey, error) {
	k, err := c.keyAt(ctx, scope, version)
	if err != nil {
		return domain.DataKey{}, err
	}
	_, v, _ := parseKeyID(k.id)
	return domain.DataKey{ID: k.id, Version: v, Key: append([]byte(nil), k.key...), Expires: k.at.Add(c.ttl())}, nil
}

func (c *EnvelopeCipher) keyAt(ctx context.Context, scope domain.ScopeKey, version int) (heldKey, error) {
	if err := ctx.Err(); err != nil {
		return heldKey{}, domain.Unavailable("the key was not read: context done", err)
	}
	if err := scope.Check("scope"); err != nil {
		return heldKey{}, err
	}
	if version == 0 {
		return c.currentKey(ctx, scope)
	}
	return c.heldKey(ctx, keyID(scope, version))
}

// KeySource is the cipher as a domain.KeySource for the content cipher
// (arbor.WithContentKeySource). It is an adapter because the cipher's own
// Rotate reports what it moved (Rotated); the source's answers the new
// version.
func (c *EnvelopeCipher) KeySource() domain.KeySource { return envelopeSource{c} }

type envelopeSource struct{ *EnvelopeCipher }

// Rotate implements domain.KeySource.
func (s envelopeSource) Rotate(ctx context.Context, scope domain.ScopeKey) (int, error) {
	r, err := s.EnvelopeCipher.Rotate(ctx, scope)
	if err != nil {
		return 0, err
	}
	_, v, _ := parseKeyID(r.KeyID)
	return v, nil
}

// SourceCipher is a domain.Cipher over a domain.KeySource: what a KMS
// author gets for the secret plane by writing only the key source.
type SourceCipher struct {
	src   domain.KeySource
	clock domain.Clock
	// Entropy is where nonces come from (crypto/rand when nil).
	Entropy io.Reader

	mu   sync.Mutex
	cur  map[domain.ScopeKey]sourceKey
	byID map[string]sourceKey
}

type sourceKey struct {
	id      string
	version int
	aead    cipher.AEAD
	expires time.Time
}

var (
	_ domain.Cipher    = (*SourceCipher)(nil)
	_ domain.Destroyer = (*SourceCipher)(nil)
)

// CipherOver is the secret plane's cipher over a key source (a KMS's), so
// an embedder with one KMS passes one adapter to arbor.WithCipher and
// arbor.WithContentKeySource. The keys are cached until the source's
// Expires (DefaultKeyTTL when it gives none).
func CipherOver(src domain.KeySource, clock domain.Clock) *SourceCipher {
	return &SourceCipher{src: src, clock: clock, cur: map[domain.ScopeKey]sourceKey{}, byID: map[string]sourceKey{}}
}

func (c *SourceCipher) entropy() io.Reader {
	if c.Entropy == nil {
		return rand.Reader
	}
	return c.Entropy
}

func (c *SourceCipher) build(dk domain.DataKey) (sourceKey, error) {
	block, err := aes.NewCipher(dk.Key)
	if err != nil {
		return sourceKey{}, domain.Internal("the key source gave a key of the wrong size", err)
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return sourceKey{}, domain.Internal("the cipher over a key source: GCM", err)
	}
	exp := dk.Expires
	if exp.IsZero() {
		exp = c.clock.Now().Add(DefaultKeyTTL)
	}
	return sourceKey{id: dk.ID, version: dk.Version, aead: g, expires: exp}, nil
}

func sourceFail(err error) error {
	if domain.As(err) != nil {
		return err
	}
	return domain.New(domain.CodeCipherUnavailable, "the key service failed: "+err.Error()).WithRetryable(true)
}

func (c *SourceCipher) key(ctx context.Context, scope domain.ScopeKey, version int) (sourceKey, error) {
	if err := ctx.Err(); err != nil {
		return sourceKey{}, domain.Unavailable("the cipher was not called: context done", err)
	}
	now := c.clock.Now()
	c.mu.Lock()
	var k sourceKey
	var ok bool
	if version == 0 {
		k, ok = c.cur[scope]
	} else {
		k, ok = c.byID[keyID(scope, version)]
	}
	c.mu.Unlock()
	if ok && now.Before(k.expires) {
		return k, nil
	}
	dk, err := c.src.DataKey(ctx, scope, version)
	if err != nil {
		return sourceKey{}, sourceFail(err)
	}
	k, err = c.build(dk)
	if err != nil {
		return sourceKey{}, err
	}
	c.mu.Lock()
	c.byID[k.id] = k
	if version == 0 {
		c.cur[scope] = k
	}
	c.mu.Unlock()
	return k, nil
}

// Encrypt implements domain.Cipher.
func (c *SourceCipher) Encrypt(ctx context.Context, scope domain.ScopeKey, id string, plaintext []byte) (domain.Envelope, error) {
	if err := scope.Check("scope"); err != nil {
		return domain.Envelope{}, err
	}
	k, err := c.key(ctx, scope, 0)
	if err != nil {
		return domain.Envelope{}, err
	}
	nonce := make([]byte, k.aead.NonceSize(), k.aead.NonceSize()+len(plaintext)+k.aead.Overhead())
	if _, err := io.ReadFull(c.entropy(), nonce); err != nil {
		return domain.Envelope{}, domain.Internal("the cipher has no entropy", err)
	}
	data := k.aead.Seal(nonce, nonce, plaintext, dataAAD(scope, id, k.id))
	return domain.Envelope{KeyID: k.id, Version: k.version, Data: data}, nil
}

// Decrypt implements domain.Cipher.
func (c *SourceCipher) Decrypt(ctx context.Context, scope domain.ScopeKey, id string, e domain.Envelope) ([]byte, error) {
	if err := scope.Check("scope"); err != nil {
		return nil, err
	}
	ks, version, ok := parseKeyID(e.KeyID)
	if !ok || ks != scope {
		return nil, gone("a value sealed under key " + e.KeyID + " is not this scope's (" + string(scope) + ")")
	}
	k, err := c.key(ctx, scope, version)
	if err != nil {
		return nil, err
	}
	n := k.aead.NonceSize()
	if len(e.Data) < n {
		return nil, gone("a sealed value too short to open")
	}
	out, err := k.aead.Open(nil, e.Data[:n], e.Data[n:], dataAAD(scope, id, e.KeyID))
	if err != nil {
		return nil, gone("the value does not open under its key (destroyed and made again, or not this record's)")
	}
	return out, nil
}

// KeySource is the source the cipher was made over: what content is sealed
// with by default on a node whose secret plane has this cipher, so one
// source backs both and an erase's key destruction reaches content.
func (c *SourceCipher) KeySource() domain.KeySource { return c.src }

// Destroy implements domain.Destroyer through the key source.
func (c *SourceCipher) Destroy(ctx context.Context, scope domain.ScopeKey) error {
	c.drop(scope)
	err := c.src.Destroy(ctx, scope)
	c.drop(scope)
	if err != nil {
		return sourceFail(err)
	}
	return nil
}

func (c *SourceCipher) drop(scope domain.ScopeKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for s := range c.cur {
		if scope.Covers(s) {
			delete(c.cur, s)
		}
	}
	for id := range c.byID {
		if s, _, ok := parseKeyID(id); ok && scope.Covers(s) {
			delete(c.byID, id)
		}
	}
}

// The digest key's lineage (decision D15): a key record of the scope's own,
// named "d<generation>" beside the data key's "v<version>", 32 random bytes
// wrapped by the parent's current data key like any key record (a rotation
// of the parent rewraps it, a destroy of the scope deletes it with the data
// keys). A rotation of the data key makes no new generation: only
// ReplaceDigestKey does.

func digestName(generation int) string { return "d" + strconv.Itoa(generation) }

func digestID(scope domain.ScopeKey, generation int) string {
	return domain.DigestKeyIDOf(scope, generation)
}

// newestDigest is the scope's newest digest key record, ok false when it
// has none.
func (c *EnvelopeCipher) newestDigest(ctx context.Context, scope domain.ScopeKey) (Record, int, bool, error) {
	rs, err := c.store.List(ctx, Filter{Scope: scope, Kind: KindKey})
	if err != nil {
		return Record{}, 0, false, err
	}
	best, bestG := Record{}, 0
	for _, r := range rs {
		if !strings.HasPrefix(r.Name, "d") {
			continue
		}
		if g, err := strconv.Atoi(r.Name[1:]); err == nil && g > bestG {
			best, bestG = r, g
		}
	}
	return best, bestG, bestG > 0, nil
}

// makeDigest writes scope's digest generation g, a new random key;
// CodeVersion when the generation exists.
func (c *EnvelopeCipher) makeDigest(ctx context.Context, scope domain.ScopeKey, g int) ([]byte, error) {
	key := make([]byte, RootKeyBytes)
	if _, err := io.ReadFull(c.entropy(), key); err != nil {
		return nil, domain.Internal("the envelope cipher has no entropy", err)
	}
	env, err := c.wrap(ctx, scope, digestName(g), key)
	if err != nil {
		return nil, err
	}
	rec := Record{Scope: scope, Kind: KindKey, Name: digestName(g), Envelope: env, Version: 1, CreatedAt: c.clock.Now().UTC()}
	if err := c.store.Write(ctx, rec, 0); err != nil {
		return nil, err
	}
	return key, nil
}

// DigestKey implements domain.KeySource for the cipher's digest keys.
func (c *EnvelopeCipher) DigestKey(ctx context.Context, scope domain.ScopeKey, generation int) (domain.DigestKey, error) {
	if err := ctx.Err(); err != nil {
		return domain.DigestKey{}, domain.Unavailable("the key was not read: context done", err)
	}
	if err := scope.Check("scope"); err != nil {
		return domain.DigestKey{}, err
	}
	now := c.clock.Now()
	c.mu.Lock()
	h, ok := c.dkeys[heldDigestKey{scope, generation}]
	c.mu.Unlock()
	if ok && now.Sub(h.at) < c.ttl() {
		return h.out(c.ttl()), nil
	}
	if generation > 0 {
		rec, err := c.store.Get(ctx, scope, KindKey, digestName(generation))
		if domain.HasCode(err, domain.CodeSecretNotFound) {
			c.forgetDigests(scope)
			return domain.DigestKey{}, gone("key " + digestID(scope, generation) + " is destroyed, or was never made")
		}
		if err != nil {
			return domain.DigestKey{}, err
		}
		key, err := c.openKey(ctx, rec)
		if err != nil {
			return domain.DigestKey{}, err
		}
		return c.holdDigest(scope, generation, 0, key, now).out(c.ttl()), nil
	}
	for range writeAttempts {
		rec, g, found, err := c.newestDigest(ctx, scope)
		if err != nil {
			return domain.DigestKey{}, err
		}
		if found {
			key, err := c.openKey(ctx, rec)
			if err != nil {
				return domain.DigestKey{}, err
			}
			return c.holdDigest(scope, g, 0, key, now).out(c.ttl()), nil
		}
		key, err := c.makeDigest(ctx, scope, 1)
		if domain.HasCode(err, CodeVersion) {
			continue // another node made it first
		}
		if err != nil {
			return domain.DigestKey{}, err
		}
		return c.holdDigest(scope, 1, 0, key, now).out(c.ttl()), nil
	}
	return domain.DigestKey{}, domain.Conflict(CodeVersion, "the digest key of "+string(scope)+" is being made elsewhere; try again")
}

// ReplaceDigestKey implements domain.KeySource: the next generation.
func (c *EnvelopeCipher) ReplaceDigestKey(ctx context.Context, scope domain.ScopeKey) (int, error) {
	if _, err := c.DigestKey(ctx, scope, 0); err != nil {
		return 0, err
	}
	for range writeAttempts {
		_, g, _, err := c.newestDigest(ctx, scope)
		if err != nil {
			return 0, err
		}
		key, err := c.makeDigest(ctx, scope, g+1)
		if domain.HasCode(err, CodeVersion) {
			continue // another node replaced it at once: the next is ours
		}
		if err != nil {
			return 0, err
		}
		c.holdDigest(scope, g+1, 0, key, c.clock.Now())
		return g + 1, nil
	}
	return 0, domain.Conflict(CodeVersion, "the digest key of "+string(scope)+" is being replaced elsewhere; try again")
}

type heldDigestKey struct {
	scope      domain.ScopeKey
	generation int // 0: the current
}

type heldDigest struct {
	generation int
	key        []byte
	at         time.Time
	scope      domain.ScopeKey
}

func (h heldDigest) out(ttl time.Duration) domain.DigestKey {
	return domain.DigestKey{ID: digestID(h.scope, h.generation), Generation: h.generation, Key: append([]byte(nil), h.key...), Expires: h.at.Add(ttl)}
}

// holdDigest keeps a generation (as itself, and as the current when it is
// the newest known: asked for as 0, or just made).
func (c *EnvelopeCipher) holdDigest(scope domain.ScopeKey, generation, asked int, key []byte, now time.Time) heldDigest {
	h := heldDigest{scope: scope, generation: generation, key: key, at: now}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dkeys[heldDigestKey{scope, generation}] = h
	if asked == 0 && (c.dkeys[heldDigestKey{scope, 0}].generation <= generation) {
		c.dkeys[heldDigestKey{scope, 0}] = h
	}
	return h
}

func (c *EnvelopeCipher) forgetDigests(scope domain.ScopeKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.dkeys {
		if scope.Covers(k.scope) {
			delete(c.dkeys, k)
		}
	}
}

var _ domain.KeyRetirer = envelopeSource{}

// RetireVersion implements domain.KeyRetirer: the data key record of one
// version is deleted, the others stay. The current version is refused (a
// scope with no current key would make a new one under the retired number).
func (s envelopeSource) RetireVersion(ctx context.Context, scope domain.ScopeKey, version int) error {
	if err := scope.Check("scope"); err != nil {
		return err
	}
	_, cur, _, err := s.EnvelopeCipher.newest(ctx, scope)
	if err != nil {
		return err
	}
	if version == cur {
		return domain.Conflict(CodeVersion, "the current key version is not retired")
	}
	if _, err := s.EnvelopeCipher.store.Delete(ctx, scope, KindKey, keyName(version)); err != nil {
		return err
	}
	s.EnvelopeCipher.Drop(Change{Scope: scope})
	return nil
}

// RetireDigest implements domain.KeyRetirer.
func (s envelopeSource) RetireDigest(ctx context.Context, scope domain.ScopeKey, generation int) error {
	if err := scope.Check("scope"); err != nil {
		return err
	}
	_, cur, _, err := s.EnvelopeCipher.newestDigest(ctx, scope)
	if err != nil {
		return err
	}
	if generation == cur {
		return domain.Conflict(CodeVersion, "the current digest generation is not retired")
	}
	if _, err := s.EnvelopeCipher.store.Delete(ctx, scope, KindKey, digestName(generation)); err != nil {
		return err
	}
	s.EnvelopeCipher.Drop(Change{Scope: scope})
	return nil
}
