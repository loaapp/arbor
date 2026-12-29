// Package cipher is the built-in content cipher
// (docs/2026-12-26-design-content-encryption.md §6, §11, §13): AES-256-GCM
// with a random nonce for a value, HMAC-SHA-256 under the scope's digest
// subkey for the keyed digest, and a STREAM-style chunked AEAD (Hoang,
// Reyhanitabar, Rogaway, Vizár 2015) for a blob. It works over a
// domain.KeySource, so plugging a key source (a KMS) is enough; it caches
// the ready AEAD of each key until the key's Expires.
//
// No deterministic mode, no AES-SIV, no Tink: two primitives, AES-GCM and
// HMAC-SHA-256, and HKDF (domain.DeriveKey) for the per-blob key.
package cipher

import (
	"context"
	"crypto/aes"
	stdcipher "crypto/cipher"
	"crypto/hmac"
	// crypto/rand is the source of nonces, salts and stream prefixes, as the
	// envelope cipher's is: domain.Random is a fast generator for draws, not
	// key material, and internal/boundaries lists this package as a user.
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// DefaultKeyTTL bounds a subkey, and a data key whose source gave no
// Expires.
const DefaultKeyTTL = time.Minute

// DefaultSegmentSize is a stream's segment: 1 MiB.
const DefaultSegmentSize = 1 << 20

// MaxSegmentKiB is the largest segment a stream may have, in KiB.
const MaxSegmentKiB = maxSegmentSize >> 10

const (
	maxSegmentSize = 16 << 20
	tagSize        = 16
	nonceSize      = 12
	saltSize       = 16
	prefixSize     = 7
)

// Cipher is the content cipher over a key source. Safe for concurrent use.
type Cipher struct {
	source domain.KeySource
	clock  domain.Clock
	// Entropy is where nonces, salts and stream prefixes come from
	// (crypto/rand when nil).
	Entropy io.Reader
	// SegmentSize is the plaintext size of a stream's segment
	// (DefaultSegmentSize when 0); a stream carries its own in its header.
	SegmentSize int
	// KeyTTL bounds a subkey, and a data or digest key whose source gave no
	// Expires (DefaultKeyTTL when 0): content.key_ttl, --content-key-ttl.
	KeyTTL time.Duration
	// StaleOK lets a key held past its Expires seal and open while its
	// source is unavailable (unavailable.cipher_key), the keys held in this
	// process only: a key the source says is gone (not_found.cipher_key, a
	// destroyed scope) is never served again. --content-key-stale-ok.
	StaleOK bool

	mu    sync.RWMutex
	cur   map[domain.ScopeKey]*held
	byID  map[string]*held
	subs  map[subKey]sub
	dkeys map[domain.ScopeKey]sub // the current digest key by scope
}

type held struct {
	id      string
	version int
	aead    stdcipher.AEAD
	expires time.Time
}

type subKey struct {
	scope   domain.ScopeKey
	version int
	purpose string
}

type sub struct {
	key     []byte
	expires time.Time
}

var _ domain.ContentCipher = (*Cipher)(nil)

// New is the content cipher over source, its caches bounded by clock.
func New(source domain.KeySource, clock domain.Clock) *Cipher {
	return &Cipher{source: source, clock: clock,
		cur: map[domain.ScopeKey]*held{}, byID: map[string]*held{}, subs: map[subKey]sub{}, dkeys: map[domain.ScopeKey]sub{}}
}

func (c *Cipher) entropy() io.Reader {
	if c.Entropy == nil {
		return rand.Reader
	}
	return c.Entropy
}

func (c *Cipher) keyTTL() time.Duration {
	if c.KeyTTL <= 0 {
		return DefaultKeyTTL
	}
	return c.KeyTTL
}

// stale says a key source's failure may be answered with the key held past
// its time: the source could not be reached (never: it said the key is
// gone) and the cipher was told to ride it out.
func (c *Cipher) stale(err error) bool {
	return c.StaleOK && domain.HasCode(err, domain.CodeCipherUnavailable)
}

func (c *Cipher) segment() int {
	if c.SegmentSize <= 0 {
		return DefaultSegmentSize
	}
	return c.SegmentSize
}

// fail makes a key source's answer one the seam's contract names: a
// domain error passes, anything else is the key service unavailable.
func fail(err error) error {
	if domain.As(err) != nil {
		return err
	}
	return domain.New(domain.CodeCipherUnavailable, "the key service failed: "+err.Error()).WithRetryable(true)
}

func entered(ctx context.Context, scope domain.ScopeKey) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("the content cipher was not called: context done", err)
	}
	return scope.Check("scope")
}

func newGCM(key []byte) (stdcipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, domain.Internal("the content cipher: a key of the wrong size", err)
	}
	g, err := stdcipher.NewGCM(block)
	if err != nil {
		return nil, domain.Internal("the content cipher: GCM", err)
	}
	return g, nil
}

// keyed builds the held key of a source's data key.
func (c *Cipher) keyed(dk domain.DataKey) (*held, error) {
	aead, err := newGCM(dk.Key)
	if err != nil {
		return nil, err
	}
	exp := dk.Expires
	if exp.IsZero() {
		exp = c.clock.Now().Add(c.keyTTL())
	}
	return &held{id: dk.ID, version: dk.Version, aead: aead, expires: exp}, nil
}

// current is the scope's newest key, ready.
func (c *Cipher) current(ctx context.Context, scope domain.ScopeKey) (*held, error) {
	now := c.clock.Now()
	c.mu.RLock()
	h, ok := c.cur[scope]
	c.mu.RUnlock()
	if ok && now.Before(h.expires) {
		return h, nil
	}
	dk, err := c.source.DataKey(ctx, scope, 0)
	if err != nil {
		if ok && c.stale(fail(err)) {
			return h, nil
		}
		return nil, fail(err)
	}
	h, err = c.keyed(dk)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.cur[scope] = h
	c.byID[h.id] = h
	c.mu.Unlock()
	return h, nil
}

// at is the scope's key at a version, ready.
func (c *Cipher) at(ctx context.Context, scope domain.ScopeKey, version int) (*held, error) {
	id := domain.KeyIDOf(scope, version)
	now := c.clock.Now()
	c.mu.RLock()
	h, ok := c.byID[id]
	c.mu.RUnlock()
	if ok && now.Before(h.expires) {
		return h, nil
	}
	dk, err := c.source.DataKey(ctx, scope, version)
	if err != nil {
		if ok && c.stale(fail(err)) {
			return h, nil
		}
		return nil, fail(err)
	}
	h, err = c.keyed(dk)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.byID[h.id] = h
	c.mu.Unlock()
	return h, nil
}

// subkey is a purpose's subkey of a scope's key at a version, cached.
func (c *Cipher) subkey(ctx context.Context, scope domain.ScopeKey, version int, purpose string) ([]byte, error) {
	k := subKey{scope, version, purpose}
	now := c.clock.Now()
	c.mu.RLock()
	s, ok := c.subs[k]
	c.mu.RUnlock()
	if ok && now.Before(s.expires) {
		return s.key, nil
	}
	key, err := c.source.Subkey(ctx, scope, version, purpose)
	if err != nil {
		if ok && c.stale(fail(err)) {
			return s.key, nil
		}
		return nil, fail(err)
	}
	c.mu.Lock()
	c.subs[k] = sub{key: key, expires: now.Add(c.keyTTL())}
	c.mu.Unlock()
	return key, nil
}

// digestKey is the scope's current digest key, cached.
func (c *Cipher) digestKey(ctx context.Context, scope domain.ScopeKey) ([]byte, error) {
	now := c.clock.Now()
	c.mu.RLock()
	d, ok := c.dkeys[scope]
	c.mu.RUnlock()
	if ok && now.Before(d.expires) {
		return d.key, nil
	}
	dk, err := c.source.DigestKey(ctx, scope, 0)
	if err != nil {
		if ok && c.stale(fail(err)) {
			return d.key, nil
		}
		return nil, fail(err)
	}
	exp := dk.Expires
	if exp.IsZero() {
		exp = now.Add(c.keyTTL())
	}
	c.mu.Lock()
	c.dkeys[scope] = sub{key: dk.Key, expires: exp}
	c.mu.Unlock()
	return dk.Key, nil
}

// drop forgets every key at and below scope.
func (c *Cipher) drop(scope domain.ScopeKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for s := range c.cur {
		if scope.Covers(s) {
			delete(c.cur, s)
		}
	}
	for id := range c.byID {
		if s, _, ok := domain.ParseKeyID(id); ok && scope.Covers(s) {
			delete(c.byID, id)
		}
	}
	for k := range c.subs {
		if scope.Covers(k.scope) {
			delete(c.subs, k)
		}
	}
	for s := range c.dkeys {
		if scope.Covers(s) {
			delete(c.dkeys, s)
		}
	}
}

func valueAAD(alg, keyID, class string) []byte {
	return []byte("arbor.content\x00" + alg + "\x00" + keyID + "\x00" + class)
}

func checkClass(class string) error {
	if class == "" {
		return domain.Invalid("a sealed value has a class", domain.FieldDetail("class", "required", "the column's class, such as kernel.body"))
	}
	return nil
}

// Seal implements domain.ContentCipher.
func (c *Cipher) Seal(ctx context.Context, scope domain.ScopeKey, class string, plaintext []byte) (string, error) {
	if err := entered(ctx, scope); err != nil {
		return "", err
	}
	if err := checkClass(class); err != nil {
		return "", err
	}
	h, err := c.current(ctx, scope)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, nonceSize, nonceSize+len(plaintext)+tagSize)
	if _, err := io.ReadFull(c.entropy(), nonce); err != nil {
		return "", domain.Internal("the content cipher has no entropy", err)
	}
	data := h.aead.Seal(nonce, nonce, plaintext, valueAAD(domain.AlgGCM, h.id, class))
	return domain.Sealed{Alg: domain.AlgGCM, KeyID: h.id, Scope: scope, Version: h.version, Data: data}.String(), nil
}

// Open implements domain.ContentCipher.
func (c *Cipher) Open(ctx context.Context, scope domain.ScopeKey, class, sealed string) ([]byte, error) {
	if err := entered(ctx, scope); err != nil {
		return nil, err
	}
	if err := checkClass(class); err != nil {
		return nil, err
	}
	p, err := domain.ParseSealed(sealed)
	if err != nil {
		return nil, err
	}
	if p.Alg != domain.AlgGCM {
		return nil, domain.New(domain.CodeContentFormat, "this node's cipher does not open algorithm "+p.Alg)
	}
	if p.Scope != scope {
		return nil, domain.New(domain.CodeContentScope, "a value sealed under "+string(p.Scope)+" sits where "+string(scope)+"'s content belongs")
	}
	h, err := c.at(ctx, scope, p.Version)
	if err != nil {
		return nil, err
	}
	if len(p.Data) < nonceSize+tagSize {
		return nil, domain.New(domain.CodeContentOpen, "a sealed value too short to open")
	}
	out, err := h.aead.Open(nil, p.Data[:nonceSize], p.Data[nonceSize:], valueAAD(p.Alg, p.KeyID, class))
	if err != nil {
		return nil, domain.New(domain.CodeContentOpen, "the value does not open under its key (another class's, tampered, or its key was destroyed and made again)")
	}
	return out, nil
}

// Digest implements domain.Digester: HMAC-SHA-256 of data under the
// scope's current digest key, lowercase hex. The digest key is a lineage
// of its own (domain.DigestKey), so a rotation of the data key does not
// move a digest; only a replacement of the digest key (the recrypt
// command's full re-hash) does.
func (c *Cipher) Digest(ctx context.Context, scope domain.ScopeKey, data []byte) (string, error) {
	if err := entered(ctx, scope); err != nil {
		return "", err
	}
	key, err := c.digestKey(ctx, scope)
	if err != nil {
		return "", err
	}
	m := hmac.New(sha256.New, key)
	m.Write(data)
	var sum [sha256.Size]byte
	return hex.EncodeToString(m.Sum(sum[:0])), nil
}

// Destroy implements domain.Destroyer.
func (c *Cipher) Destroy(ctx context.Context, scope domain.ScopeKey) error {
	if err := entered(ctx, scope); err != nil {
		return err
	}
	c.drop(scope)
	err := c.source.Destroy(ctx, scope)
	c.drop(scope)
	if err != nil {
		return fail(err)
	}
	return nil
}

// --- the stream ---

// A sealed stream: a header, then segments.
//
//	"enc1c" | u16 length of the key id | key id | salt (16) | nonce prefix (7) | u32 segment size
//
// each segment the AES-256-GCM seal of up to segment-size bytes under the
// blob's key (HKDF of the scope's stream subkey, the salt, class and ref),
// nonce = prefix | u32 segment index | final flag (1 on the last segment),
// the header as associated data. A truncated stream has no segment flagged
// final, a reordered or dropped segment has a wrong index, a segment of
// another blob has another key.
var streamMagic = []byte("enc1" + domain.AlgStream)

func streamInfo(class, ref string) string {
	return "arbor.content.stream\x00" + class + "\x00" + ref
}

func segmentNonce(prefix []byte, index uint32, final bool) [nonceSize]byte {
	var n [nonceSize]byte
	copy(n[:], prefix)
	binary.BigEndian.PutUint32(n[prefixSize:], index)
	if final {
		n[nonceSize-1] = 1
	}
	return n
}

// blobKey is the AEAD of one blob.
func (c *Cipher) blobAEAD(ctx context.Context, scope domain.ScopeKey, version int, salt []byte, class, ref string) (stdcipher.AEAD, error) {
	sk, err := c.subkey(ctx, scope, version, domain.PurposeStream)
	if err != nil {
		return nil, err
	}
	k, err := domain.DeriveKey(sk, salt, streamInfo(class, ref))
	if err != nil {
		return nil, err
	}
	return newGCM(k)
}

// SealStream implements domain.ContentCipher.
func (c *Cipher) SealStream(ctx context.Context, scope domain.ScopeKey, class, ref string, plaintext io.Reader, sealed io.Writer) error {
	if err := entered(ctx, scope); err != nil {
		return err
	}
	if err := checkClass(class); err != nil {
		return err
	}
	seg := c.segment()
	if seg > maxSegmentSize {
		return domain.Invalid("a stream's segment is at most 16 MiB")
	}
	h, err := c.current(ctx, scope)
	if err != nil {
		return err
	}
	rnd := make([]byte, saltSize+prefixSize)
	if _, err := io.ReadFull(c.entropy(), rnd); err != nil {
		return domain.Internal("the content cipher has no entropy", err)
	}
	salt, prefix := rnd[:saltSize], rnd[saltSize:]
	aead, err := c.blobAEAD(ctx, scope, h.version, salt, class, ref)
	if err != nil {
		return err
	}
	hdr := make([]byte, 0, len(streamMagic)+2+len(h.id)+saltSize+prefixSize+4)
	hdr = append(hdr, streamMagic...)
	hdr = binary.BigEndian.AppendUint16(hdr, uint16(len(h.id)))
	hdr = append(hdr, h.id...)
	hdr = append(hdr, salt...)
	hdr = append(hdr, prefix...)
	hdr = binary.BigEndian.AppendUint32(hdr, uint32(seg))
	if _, err := sealed.Write(hdr); err != nil {
		return err
	}

	// fill reads the next segment: its length and whether the input is
	// exhausted with it.
	fill := func(b []byte) (int, bool, error) {
		n, err := io.ReadFull(plaintext, b)
		switch {
		case err == nil:
			return n, false, nil
		case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
			return n, true, nil
		}
		return n, false, err
	}
	cur, next := make([]byte, seg), make([]byte, seg)
	out := make([]byte, 0, seg+tagSize)
	n, eof, err := fill(cur)
	if err != nil {
		return err
	}
	for index := uint64(0); ; index++ {
		if index > uint64(^uint32(0)) {
			return domain.Invalid("a stream is at most 2^32 segments")
		}
		if err := ctx.Err(); err != nil {
			return domain.Unavailable("the stream was not sealed: context done", err)
		}
		final := eof
		var nn int
		var neof bool
		if !final {
			if nn, neof, err = fill(next); err != nil {
				return err
			}
			final = nn == 0
		}
		nonce := segmentNonce(prefix, uint32(index), final)
		out = aead.Seal(out[:0], nonce[:], cur[:n], hdr)
		if _, err := sealed.Write(out); err != nil {
			return err
		}
		if final {
			return nil
		}
		cur, next, n, eof = next, cur, nn, neof
	}
}

// reader is an open sealed stream.
type reader struct {
	src      io.ReaderAt
	aead     stdcipher.AEAD
	hdr      []byte
	prefix   []byte
	hdrLen   int64
	seg      int64
	segs     int64 // the number of segments
	lastSize int64 // the last segment's plaintext size
	size     int64
}

// OpenAt implements domain.ContentCipher. It authenticates the last
// segment, so a truncated or extended stream is refused here.
func (c *Cipher) OpenAt(ctx context.Context, scope domain.ScopeKey, class, ref string, sealed io.ReaderAt, size int64) (domain.ContentReader, error) {
	if err := entered(ctx, scope); err != nil {
		return nil, err
	}
	if err := checkClass(class); err != nil {
		return nil, err
	}
	bad := func(why string) error { return domain.New(domain.CodeContentOpen, "a sealed stream "+why) }
	head := make([]byte, len(streamMagic)+2)
	if size < int64(len(head)) {
		return nil, bad("is too short to hold its header")
	}
	if err := readFull(sealed, head, 0); err != nil {
		return nil, err
	}
	if string(head[:len(streamMagic)]) != string(streamMagic) {
		if domain.IsSealed(string(head)) {
			return nil, domain.New(domain.CodeContentFormat, "this node's cipher does not open this algorithm")
		}
		return nil, domain.New(domain.CodeContentUnsealed, "a blob that is not sealed where only a sealed blob is admitted")
	}
	idLen := int64(binary.BigEndian.Uint16(head[len(streamMagic):]))
	hdrLen := int64(len(head)) + idLen + saltSize + prefixSize + 4
	if size < hdrLen {
		return nil, bad("is too short to hold its header")
	}
	hdr := make([]byte, hdrLen)
	if err := readFull(sealed, hdr, 0); err != nil {
		return nil, err
	}
	id := string(hdr[len(head) : len(head)+int(idLen)])
	keyScope, version, ok := domain.ParseKeyID(id)
	if !ok {
		return nil, domain.New(domain.CodeContentFormat, "a sealed stream's key id is not <scope>#v<n>")
	}
	if keyScope != scope {
		return nil, domain.New(domain.CodeContentScope, "a stream sealed under "+string(keyScope)+" sits where "+string(scope)+"'s content belongs")
	}
	rest := hdr[len(head)+int(idLen):]
	salt, prefix := rest[:saltSize], rest[saltSize:saltSize+prefixSize]
	seg := int64(binary.BigEndian.Uint32(rest[saltSize+prefixSize:]))
	if seg < 1 || seg > maxSegmentSize {
		return nil, bad("has a segment size out of bounds")
	}
	if _, err := c.at(ctx, scope, version); err != nil { // the key must exist: not_found.cipher_key
		return nil, err
	}
	aead, err := c.blobAEAD(ctx, scope, version, salt, class, ref)
	if err != nil {
		return nil, err
	}
	body := size - hdrLen
	full := seg + tagSize
	segs, rem := body/full, body%full
	lastSize := seg
	if rem != 0 {
		if rem < tagSize {
			return nil, bad("ends inside a segment's tag")
		}
		segs++
		lastSize = rem - tagSize
	}
	if segs == 0 {
		return nil, bad("has no segment: it was truncated")
	}
	r := &reader{src: sealed, aead: aead, hdr: hdr, prefix: prefix, hdrLen: hdrLen, seg: seg, segs: segs,
		lastSize: lastSize, size: (segs-1)*seg + lastSize}
	if _, err := r.segment(segs-1, make([]byte, 0, full)); err != nil {
		return nil, err
	}
	return r, nil
}

func readFull(r io.ReaderAt, p []byte, off int64) error {
	n, err := r.ReadAt(p, off)
	if n == len(p) {
		return nil
	}
	if err == nil || errors.Is(err, io.EOF) {
		return domain.New(domain.CodeContentOpen, "a sealed stream is shorter than its size says: it was truncated")
	}
	return domain.Unavailable("a sealed stream was not read", err)
}

// segment opens segment i, reading its ciphertext into buf's space.
func (r *reader) segment(i int64, buf []byte) ([]byte, error) {
	n := r.seg + tagSize
	if i == r.segs-1 {
		n = r.lastSize + tagSize
	}
	if int64(cap(buf)) < n {
		buf = make([]byte, 0, r.seg+tagSize)
	}
	ct := buf[:n]
	if err := readFull(r.src, ct, r.hdrLen+i*(r.seg+tagSize)); err != nil {
		return nil, err
	}
	nonce := segmentNonce(r.prefix, uint32(i), i == r.segs-1)
	pt, err := r.aead.Open(ct[:0], nonce[:], ct, r.hdr)
	if err != nil {
		return nil, domain.New(domain.CodeContentOpen, "a segment of the sealed stream does not open: it was tampered with, reordered, truncated or is another blob's")
	}
	return pt, nil
}

// Size implements domain.ContentReader.
func (r *reader) Size() int64 { return r.size }

// ReadAt implements domain.ContentReader.
func (r *reader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, domain.Invalid("a negative offset")
	}
	if off >= r.size {
		if len(p) == 0 {
			return 0, nil
		}
		return 0, io.EOF
	}
	buf := make([]byte, 0, r.seg+tagSize)
	read := 0
	for read < len(p) && off < r.size {
		i := off / r.seg
		pt, err := r.segment(i, buf)
		if err != nil {
			return read, err
		}
		n := copy(p[read:], pt[off-i*r.seg:])
		read += n
		off += int64(n)
	}
	if read < len(p) {
		return read, io.EOF
	}
	return read, nil
}

var _ domain.KeyForgetter = (*Cipher)(nil)

// Forget drops the keys this cipher holds for scope (and below), so the next
// call asks the source: a recrypt that has just rotated or replaced a key
// uses the new one at once on this node.
func (c *Cipher) Forget(scope domain.ScopeKey) { c.drop(scope) }
