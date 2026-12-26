// Package ciphertest is the contract suite of the content seam
// (docs/2026-12-26-design-content-encryption.md §13): Run holds every
// domain.KeySource and domain.ContentCipher to the same behaviour, and
// Fake is an in-memory key source standing in for a KMS, with the failure
// modes a real one has (the way fakeissuer stands in for an issuer).
package ciphertest

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Clock is a manual clock the Fake and a cipher over it share.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// NewClock is a clock at t.
func NewClock(t time.Time) *Clock { return &Clock{now: t} }

// Now implements domain.Clock.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward by d.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// DefaultTTL is how long a Fake's key may be cached.
const DefaultTTL = time.Minute

// Fake is an in-memory domain.KeySource: random 32-byte keys per scope and
// version, made on first use, with counters and faults. Safe for
// concurrent use.
type Fake struct {
	Clock domain.Clock
	// TTL is a key's Expires from the call (DefaultTTL when 0).
	TTL time.Duration
	// Entropy is where keys come from (crypto/rand when nil).
	Entropy io.Reader

	mu      sync.Mutex
	keys    map[domain.ScopeKey]map[int][]byte
	latest  map[domain.ScopeKey]int
	calls   map[string]int
	down    bool
	failing map[string]int
}

var _ domain.KeySource = (*Fake)(nil)

// NewFake is a Fake on clock.
func NewFake(clock domain.Clock) *Fake {
	return &Fake{Clock: clock, keys: map[domain.ScopeKey]map[int][]byte{}, latest: map[domain.ScopeKey]int{},
		calls: map[string]int{}, failing: map[string]int{}}
}

// SetDown makes every call answer unavailable.cipher_key (the key
// service is down) until it is set false.
func (f *Fake) SetDown(down bool) { f.mu.Lock(); f.down = down; f.mu.Unlock() }

// FailNext makes the next n calls of op ("DataKey", "Subkey", "Rotate",
// "Destroy") answer unavailable.cipher_key.
func (f *Fake) FailNext(op string, n int) { f.mu.Lock(); f.failing[op] = n; f.mu.Unlock() }

// Calls is the number of calls the key service has had.
func (f *Fake) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		n += c
	}
	return n
}

// CallsOf is the number of calls of op.
func (f *Fake) CallsOf(op string) int { f.mu.Lock(); defer f.mu.Unlock(); return f.calls[op] }

// Scopes lists the scopes holding a key, sorted.
func (f *Fake) Scopes() []domain.ScopeKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.ScopeKey
	for s := range f.keys {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (f *Fake) ttl() time.Duration {
	if f.TTL <= 0 {
		return DefaultTTL
	}
	return f.TTL
}

// enter counts a call and applies the faults; the lock is held on success.
func (f *Fake) enter(ctx context.Context, op string, scope domain.ScopeKey) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("the key service was not called: context done", err)
	}
	if err := scope.Check("scope"); err != nil {
		return err
	}
	f.mu.Lock()
	f.calls[op]++
	if f.down || f.failing[op] > 0 {
		if f.failing[op] > 0 {
			f.failing[op]--
		}
		f.mu.Unlock()
		return domain.New(domain.CodeCipherUnavailable, "the key service is unavailable").WithRetryable(true)
	}
	return nil
}

func (f *Fake) make(scope domain.ScopeKey, version int) ([]byte, error) {
	e := f.Entropy
	if e == nil {
		e = rand.Reader
	}
	k := make([]byte, 32)
	if _, err := io.ReadFull(e, k); err != nil {
		return nil, domain.Internal("the fake key source has no entropy", err)
	}
	if f.keys[scope] == nil {
		f.keys[scope] = map[int][]byte{}
	}
	f.keys[scope][version] = k
	if version > f.latest[scope] {
		f.latest[scope] = version
	}
	return k, nil
}

func (f *Fake) key(scope domain.ScopeKey, version int) (int, []byte, error) {
	if version == 0 {
		if f.latest[scope] == 0 {
			k, err := f.make(scope, 1)
			return 1, k, err
		}
		version = f.latest[scope]
	}
	k, ok := f.keys[scope][version]
	if !ok {
		return 0, nil, domain.New(domain.CodeCipherKey, "key "+domain.KeyIDOf(scope, version)+" is destroyed, or was never made").WithRetryable(false)
	}
	return version, k, nil
}

// DataKey implements domain.KeySource.
func (f *Fake) DataKey(ctx context.Context, scope domain.ScopeKey, version int) (domain.DataKey, error) {
	if err := f.enter(ctx, "DataKey", scope); err != nil {
		return domain.DataKey{}, err
	}
	defer f.mu.Unlock()
	v, k, err := f.key(scope, version)
	if err != nil {
		return domain.DataKey{}, err
	}
	return domain.DataKey{ID: domain.KeyIDOf(scope, v), Version: v, Key: append([]byte(nil), k...), Expires: f.Clock.Now().Add(f.ttl())}, nil
}

// Subkey implements domain.KeySource.
func (f *Fake) Subkey(ctx context.Context, scope domain.ScopeKey, version int, purpose string) ([]byte, error) {
	if err := f.enter(ctx, "Subkey", scope); err != nil {
		return nil, err
	}
	defer f.mu.Unlock()
	_, k, err := f.key(scope, version)
	if err != nil {
		return nil, err
	}
	return domain.DeriveKey(k, nil, domain.SubkeyInfo(scope, purpose))
}

// Rotate implements domain.KeySource.
func (f *Fake) Rotate(ctx context.Context, scope domain.ScopeKey) (int, error) {
	if err := f.enter(ctx, "Rotate", scope); err != nil {
		return 0, err
	}
	defer f.mu.Unlock()
	if f.latest[scope] == 0 {
		if _, err := f.make(scope, 1); err != nil {
			return 0, err
		}
	}
	v := f.latest[scope] + 1
	_, err := f.make(scope, v)
	return v, err
}

// Destroy implements domain.Destroyer: the scope's keys and every key
// below it are gone; a later call makes a new key at version 1.
func (f *Fake) Destroy(ctx context.Context, scope domain.ScopeKey) error {
	if err := f.enter(ctx, "Destroy", scope); err != nil {
		return err
	}
	defer f.mu.Unlock()
	for s := range f.keys {
		if scope.Covers(s) {
			delete(f.keys, s)
			delete(f.latest, s)
		}
	}
	return nil
}

// HMACHex is HMAC-SHA-256 of data under key, lowercase hex: the keyed
// digest, computed independently of any cipher for a test to compare.
func HMACHex(key, data []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	return hex.EncodeToString(m.Sum(nil))
}
