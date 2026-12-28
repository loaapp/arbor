// Package ephemeral is the content codec over the ephemeral store
// (docs/2026-12-26-design-content-encryption.md §10 and A.6, wave C8): a
// decorator over a domain.EphemeralStore that seals what a session's keys
// hold, so a Redis dump or a replica's memory reads no model text, no user
// text and no tool result.
//
// What is sealed (domain.IsContentKey): the fields payload and text of an
// outbox or delta stream's entries, the values of a ctx.kv hash and the value
// of a context cache. What is not: the keys and the hash's field names (app
// vocabulary, documented as control), every other field of an entry (kind,
// epoch, for, at, prev, trace_context), the stream ids, the TTLs, and every
// key that is not a session's content (the fleet's health and reflections,
// node events, telemetry, the series).
//
// A value is sealed under the scope of the session its key names
// (domain.ContentScope of the session row, read through a SessionReader at
// each call and never cached), with a class that binds the value to its place:
// the field, the session, the key's name and, for a hash, the field name, so
// a sealed value moved to another entry's field, key or session does not
// open. A read checks the value's scope against the row's (the cipher refuses
// another, internal.content_scope) and a value that is not sealed where a
// sealed one is required is internal.content_unsealed: a sealing store fails
// closed. Reads look the session up once per session per call, whatever the
// number of entries.
//
// The per-token path does not look the row up: the store is a
// domain.EphemeralSealer, and a turn asks for its session's scope once and
// appends through AppendStreamIn. The sweeper and the pump, which write for
// every session, take the lookup per append.
//
// It imports domain only. The root wires it over the store it opens, beneath
// the chaos decorator of a --dev node.
package ephemeral

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// ClassPrefix is the associated-data prefix of every value this codec seals.
const ClassPrefix = "ephemeral."

// the fields of a stream entry that hold content (§A.6)
var streamContentFields = [...]string{domain.StreamFieldPayload, domain.StreamFieldText}

// Store is a domain.EphemeralStore whose session content is sealed.
type Store struct {
	inner  domain.EphemeralStore
	sealer domain.ModuleSealer
}

var (
	_ domain.EphemeralStore  = (*Store)(nil)
	_ domain.EphemeralSealer = (*Store)(nil)
)

// Seal puts the sealing codec over inner: session content is sealed with the
// sealer's cipher under the scope of the session row its Sessions reader
// answers.
func Seal(inner domain.EphemeralStore, sealer domain.ModuleSealer) *Store {
	return &Store{inner: inner, sealer: sealer}
}

// Unwrap is the store the codec sits over.
func (s *Store) Unwrap() domain.EphemeralStore { return s.inner }

// the class of a stream entry's field, a hash value and a plain value: each
// names its place, so a sealed value read from another one does not open
func streamClass(field string, k domain.Key) string {
	return ClassPrefix + "stream." + field + "/" + k.Session + "/" + k.Name
}
func hashClass(k domain.Key, field string) string {
	return ClassPrefix + "hash/" + k.Session + "/" + k.Name + "/" + field
}
func valueClass(k domain.Key) string { return ClassPrefix + "value/" + k.Session + "/" + k.Name }

// SessionScope implements domain.EphemeralSealer.
func (s *Store) SessionScope(ctx context.Context, session string) (domain.ScopeKey, error) {
	return s.sealer.SessionScope(ctx, session)
}

// ---- streams ----------------------------------------------------------------

func hasContent(fields map[string]string) bool {
	for _, f := range streamContentFields {
		if fields[f] != "" {
			return true
		}
	}
	return false
}

// sealFields is fields with its content fields sealed (a copy: the caller's
// map is never changed).
func (s *Store) sealFields(ctx context.Context, scope domain.ScopeKey, key domain.Key, fields map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(fields))
	for k, v := range fields {
		out[k] = v
	}
	for _, f := range streamContentFields {
		if v, ok := fields[f]; ok {
			sealed, err := s.sealer.Seal(ctx, scope, streamClass(f, key), v)
			if err != nil {
				return nil, err
			}
			out[f] = sealed
		}
	}
	return out, nil
}

// AppendStream seals the entry's payload and text under the scope of the
// session the key names.
func (s *Store) AppendStream(ctx context.Context, key domain.Key, id *domain.StreamID, fields map[string]string, opts domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	if !domain.IsContentKey(key) || !hasContent(fields) {
		return s.inner.AppendStream(ctx, key, id, fields, opts, now)
	}
	scope, err := s.sealer.SessionScope(ctx, key.Session)
	if err != nil {
		return domain.StreamID{}, err
	}
	return s.AppendStreamIn(ctx, scope, key, id, fields, opts, now)
}

// AppendStreamIn implements domain.EphemeralSealer: AppendStream under a
// scope the caller states.
func (s *Store) AppendStreamIn(ctx context.Context, scope domain.ScopeKey, key domain.Key, id *domain.StreamID, fields map[string]string, opts domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	if !domain.IsContentKey(key) || !hasContent(fields) {
		return s.inner.AppendStream(ctx, key, id, fields, opts, now)
	}
	sealed, err := s.sealFields(ctx, scope, key, fields)
	if err != nil {
		return domain.StreamID{}, err
	}
	return s.inner.AppendStream(ctx, key, id, sealed, opts, now)
}

// scopes answers the scope of each session once for the length of one call.
type scopes struct {
	s *Store
	m map[string]domain.ScopeKey
}

func (c *scopes) of(ctx context.Context, session string) (domain.ScopeKey, error) {
	if sc, ok := c.m[session]; ok {
		return sc, nil
	}
	sc, err := c.s.sealer.SessionScope(ctx, session)
	if err != nil {
		return "", err
	}
	if c.m == nil {
		c.m = map[string]domain.ScopeKey{}
	}
	c.m[session] = sc
	return sc, nil
}

// ReadStreams reads and opens the entries.
func (s *Store) ReadStreams(ctx context.Context, reads []domain.StreamRead, limit int, block bool, now time.Time) ([]domain.StreamBatch, error) {
	batches, err := s.inner.ReadStreams(ctx, reads, limit, block, now)
	if err != nil {
		return nil, err
	}
	sc := scopes{s: s}
	for bi := range batches {
		b := &batches[bi]
		if !domain.IsContentKey(b.Key) {
			continue
		}
		for ei := range b.Entries {
			e := &b.Entries[ei]
			if !hasField(e.Fields) {
				continue
			}
			scope, err := sc.of(ctx, b.Key.Session)
			if err != nil {
				return nil, err
			}
			opened := make(map[string]string, len(e.Fields))
			for k, v := range e.Fields {
				opened[k] = v
			}
			for _, f := range streamContentFields {
				v, ok := e.Fields[f]
				if !ok {
					continue
				}
				plain, err := s.sealer.Open(ctx, scope, streamClass(f, b.Key), v)
				if err != nil {
					return nil, err
				}
				opened[f] = plain
			}
			e.Fields = opened
		}
	}
	return batches, nil
}

func hasField(fields map[string]string) bool {
	for _, f := range streamContentFields {
		if _, ok := fields[f]; ok {
			return true
		}
	}
	return false
}

func (s *Store) StreamInfo(ctx context.Context, key domain.Key, now time.Time) (domain.StreamInfo, error) {
	return s.inner.StreamInfo(ctx, key, now)
}

func (s *Store) StreamExpiry(ctx context.Context, key domain.Key, now time.Time) (time.Time, error) {
	return s.inner.StreamExpiry(ctx, key, now)
}

// ---- hashes (ctx.kv) --------------------------------------------------------

// HashSet seals the value; the field name stays clear.
func (s *Store) HashSet(ctx context.Context, key domain.Key, field, value string, ttl time.Duration, now time.Time) error {
	if !domain.IsContentKey(key) || value == "" {
		return s.inner.HashSet(ctx, key, field, value, ttl, now)
	}
	scope, err := s.sealer.SessionScope(ctx, key.Session)
	if err != nil {
		return err
	}
	sealed, err := s.sealer.Seal(ctx, scope, hashClass(key, field), value)
	if err != nil {
		return err
	}
	return s.inner.HashSet(ctx, key, field, sealed, ttl, now)
}

// HashGet opens the value.
func (s *Store) HashGet(ctx context.Context, key domain.Key, field string, now time.Time) (string, bool, error) {
	v, ok, err := s.inner.HashGet(ctx, key, field, now)
	if err != nil || !ok || !domain.IsContentKey(key) || v == "" {
		return v, ok, err
	}
	scope, err := s.sealer.SessionScope(ctx, key.Session)
	if err != nil {
		return "", false, err
	}
	plain, err := s.sealer.Open(ctx, scope, hashClass(key, field), v)
	if err != nil {
		return "", false, err
	}
	return plain, true, nil
}

// HashGetAll opens every value.
func (s *Store) HashGetAll(ctx context.Context, key domain.Key, now time.Time) (map[string]string, error) {
	all, err := s.inner.HashGetAll(ctx, key, now)
	if err != nil || !domain.IsContentKey(key) || len(all) == 0 {
		return all, err
	}
	scope, err := s.sealer.SessionScope(ctx, key.Session)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(all))
	for f, v := range all {
		plain, err := s.sealer.Open(ctx, scope, hashClass(key, f), v)
		if err != nil {
			return nil, err
		}
		out[f] = plain
	}
	return out, nil
}

func (s *Store) HashDel(ctx context.Context, key domain.Key, field string, now time.Time) error {
	return s.inner.HashDel(ctx, key, field, now)
}

// ---- values (the context cache) ---------------------------------------------

// Set seals the value.
func (s *Store) Set(ctx context.Context, key domain.Key, value []byte, ttl time.Duration, now time.Time) error {
	if !domain.IsContentKey(key) || len(value) == 0 {
		return s.inner.Set(ctx, key, value, ttl, now)
	}
	scope, err := s.sealer.SessionScope(ctx, key.Session)
	if err != nil {
		return err
	}
	sealed, err := s.sealer.Seal(ctx, scope, valueClass(key), string(value))
	if err != nil {
		return err
	}
	return s.inner.Set(ctx, key, []byte(sealed), ttl, now)
}

// Get opens the value.
func (s *Store) Get(ctx context.Context, key domain.Key, now time.Time) ([]byte, bool, error) {
	v, ok, err := s.inner.Get(ctx, key, now)
	if err != nil || !ok || !domain.IsContentKey(key) || len(v) == 0 {
		return v, ok, err
	}
	scope, err := s.sealer.SessionScope(ctx, key.Session)
	if err != nil {
		return nil, false, err
	}
	plain, err := s.sealer.Open(ctx, scope, valueClass(key), string(v))
	if err != nil {
		return nil, false, err
	}
	return []byte(plain), true, nil
}

func (s *Store) Del(ctx context.Context, key domain.Key) error { return s.inner.Del(ctx, key) }

// The probes a store may offer a test (ephemeraltest's waiter, readersWaiter
// and Counter): the codec passes each through to the store beneath, so the
// contract suite sees the store it runs on. A store with none answers at
// once (Waiting, ReadersWaiting) or says it cannot count (KeyCount).

// Waiting is closed once a blocking read waits on key.
func (s *Store) Waiting(key domain.Key) <-chan struct{} {
	if w, ok := s.inner.(interface {
		Waiting(domain.Key) <-chan struct{}
	}); ok {
		return w.Waiting(key)
	}
	return closed()
}

// ReadersWaiting is closed once a blocking read waits on every one of keys.
func (s *Store) ReadersWaiting(keys []domain.Key) <-chan struct{} {
	if w, ok := s.inner.(interface {
		ReadersWaiting([]domain.Key) <-chan struct{}
	}); ok {
		return w.ReadersWaiting(keys)
	}
	return closed()
}

// KeyCount is the number of keys the store beneath holds.
func (s *Store) KeyCount() (int, error) {
	c, ok := s.inner.(interface{ KeyCount() (int, error) })
	if !ok {
		return 0, domain.New("internal.store", "the store beneath the ephemeral codec cannot count its keys")
	}
	return c.KeyCount()
}

func closed() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}
