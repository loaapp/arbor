package ephemeral_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/ephemeral"
	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ephemeraltest"
	"github.com/loaapp/arbor/store/memory"
)

var (
	ctx = context.Background()
	t0  = ephemeraltest.T0()
)

// parkedReaders tells the contract suite when every blocking read it started
// waits (the memory store's Waiting, by key), as store/memory's own test does.
type parkedReaders struct{ *memory.EphemeralStore }

func (p parkedReaders) ReadersWaiting(keys []domain.Key) <-chan struct{} {
	done := make(chan struct{})
	waits := make([]<-chan struct{}, len(keys))
	for i, k := range keys {
		waits[i] = p.Waiting(k)
	}
	go func() {
		for _, w := range waits {
			<-w
		}
		close(done)
	}()
	return done
}

// countingSessions counts the session rows the codec reads.
type countingSessions struct {
	domain.SessionReader
	n atomic.Int64
}

func (c *countingSessions) GetSession(ctx context.Context, id string) (domain.Session, error) {
	c.n.Add(1)
	return c.SessionReader.GetSession(ctx, id)
}

type rig struct {
	*sealtest.Rig
	inner *memory.EphemeralStore
	store *ephemeral.Store
	rows  *countingSessions
}

func newRig(t *testing.T, rows map[string]domain.Session) *rig {
	t.Helper()
	cs := &countingSessions{SessionReader: sealtest.Sessions{App: "app", Partition: "p1", Rows: rows}}
	r := sealtest.NewWith(cs)
	inner := memory.NewEphemeralStore()
	return &rig{Rig: r, inner: inner, store: ephemeral.Seal(inner, r.Sealer), rows: cs}
}

// The contract suite, through the codec, on the memory store.
func TestContractSealed(t *testing.T) {
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		return newRig(t, nil).wrapped(parkedReaders{memory.NewEphemeralStore()})
	})
}

func (r *rig) wrapped(inner domain.EphemeralStore) *ephemeral.Store {
	return ephemeral.Seal(inner, r.Sealer)
}

// The failure modes through the codec: the store beneath down, every call
// unavailable and retryable, and what was there before is there after.
func TestFaultsSealed(t *testing.T) {
	ephemeraltest.RunFaults(t, func(t *testing.T) (domain.EphemeralStore, func(bool)) {
		inner := memory.NewEphemeralStore()
		return newRig(t, nil).wrapped(inner), inner.Unavailable
	})
}

func raw(t *testing.T, inner domain.EphemeralStore, key domain.Key) []domain.Entry {
	t.Helper()
	b, err := inner.ReadStreams(ctx, []domain.StreamRead{{Key: key}}, 100, false, t0)
	require.NoError(t, err)
	if len(b) == 0 {
		return nil
	}
	return b[0].Entries
}

// A planted string never reaches the store beneath: the delta's text, the
// outbox's payload, a kv value and a context cache are sealed there, and come
// back opened.
func TestAPlantedStringIsNotInTheStoreBeneath(t *testing.T) {
	r := newRig(t, nil)
	const plant = "PLANTED the customer's card number 4111"
	deltas, outbox := domain.DeltaStreamKey("s1", "a1"), domain.OutboxStreamKey("s1", "a1")
	kv, cache := domain.KVKey("s1", "a1"), domain.ContextKey("s1", "a1")

	_, err := r.store.AppendStream(ctx, deltas, nil, map[string]string{"text": plant, "epoch": "3"}, domain.AppendOpts{}, t0)
	require.NoError(t, err)
	_, err = r.store.AppendStream(ctx, outbox, &domain.StreamID{Major: 3}, map[string]string{"kind": "reply", "payload": `{"text":"` + plant + `"}`, "prev": "0"}, domain.AppendOpts{}, t0)
	require.NoError(t, err)
	require.NoError(t, r.store.HashSet(ctx, kv, "note", plant, 0, t0))
	require.NoError(t, r.store.Set(ctx, cache, []byte(`{"items":["`+plant+`"]}`), 0, t0))

	for _, e := range raw(t, r.inner, deltas) {
		assert.NotContains(t, fmt.Sprint(e.Fields), "PLANTED")
		assert.True(t, domain.IsSealed(e.Fields["text"]), "the text is sealed: %v", e.Fields)
		assert.Equal(t, "3", e.Fields["epoch"], "the control fields stay clear")
	}
	for _, e := range raw(t, r.inner, outbox) {
		assert.NotContains(t, fmt.Sprint(e.Fields), "PLANTED")
		assert.True(t, domain.IsSealed(e.Fields["payload"]))
		assert.Equal(t, "reply", e.Fields["kind"])
		assert.Equal(t, "0", e.Fields["prev"])
	}
	all, err := r.inner.HashGetAll(ctx, kv, t0)
	require.NoError(t, err)
	assert.NotContains(t, fmt.Sprint(all), "PLANTED")
	assert.Contains(t, all, "note", "the field name is control, in clear")
	v, _, err := r.inner.Get(ctx, cache, t0)
	require.NoError(t, err)
	assert.NotContains(t, string(v), "PLANTED")

	// and a reader through the codec has it all
	for _, e := range raw(t, r.store, deltas) {
		assert.Equal(t, plant, e.Fields["text"])
	}
	for _, e := range raw(t, r.store, outbox) {
		assert.Contains(t, e.Fields["payload"], plant)
	}
	got, ok, err := r.store.HashGet(ctx, kv, "note", t0)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, plant, got)
	c, ok, err := r.store.Get(ctx, cache, t0)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Contains(t, string(c), plant)
}

// The caller's field map is never changed, and a key that is not a session's
// content is stored as it is (the fleet's, node events, telemetry).
func TestOnlyASessionsContentIsSealed(t *testing.T) {
	r := newRig(t, nil)
	f := map[string]string{"text": "hello"}
	_, err := r.store.AppendStream(ctx, domain.DeltaStreamKey("s1", "a1"), nil, f, domain.AppendOpts{}, t0)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"text": "hello"}, f)

	for _, k := range []domain.Key{domain.NodeEventsKey("n1"), {Session: "s1", Name: "telemetry:traces"}, {Session: "trace:x", Name: "entries"}, {Session: "s1", Name: "events"}} {
		_, err := r.store.AppendStream(ctx, k, nil, map[string]string{"text": "visible", "payload": "visible"}, domain.AppendOpts{}, t0)
		require.NoError(t, err)
		es := raw(t, r.inner, k)
		require.Len(t, es, 1, k.Name)
		assert.Equal(t, "visible", es[0].Fields["text"], k.Name)
	}
	require.NoError(t, r.store.HashSet(ctx, domain.FleetKey(), "n1", "reflection", 0, t0))
	all, err := r.inner.HashGetAll(ctx, domain.FleetKey(), t0)
	require.NoError(t, err)
	assert.Equal(t, "reflection", all["n1"])
	assert.Zero(t, r.rows.n.Load()-1, "a key that is no session's content reads no session row (the one read is the delta's own)")
}

// A store that holds a plain value where a sealed one is required fails
// closed, naming the class: it never returns it as content.
func TestAPlainValueInASealingStoreFailsClosed(t *testing.T) {
	r := newRig(t, nil)
	deltas := domain.DeltaStreamKey("s1", "a1")
	_, err := r.inner.AppendStream(ctx, deltas, nil, map[string]string{"text": "plain"}, domain.AppendOpts{}, t0)
	require.NoError(t, err)
	_, err = r.store.ReadStreams(ctx, []domain.StreamRead{{Key: deltas}}, 10, false, t0)
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)

	require.NoError(t, r.inner.HashSet(ctx, domain.KVKey("s1", "a1"), "f", "plain", 0, t0))
	_, _, err = r.store.HashGet(ctx, domain.KVKey("s1", "a1"), "f", t0)
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
	_, err = r.store.HashGetAll(ctx, domain.KVKey("s1", "a1"), t0)
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)

	require.NoError(t, r.inner.Set(ctx, domain.ContextKey("s1", "a1"), []byte("plain"), 0, t0))
	_, _, err = r.store.Get(ctx, domain.ContextKey("s1", "a1"), t0)
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
}

// A sealed value copied by someone with write access to the store into another
// field, key or session does not open: its class binds it to its place.
func TestASealedValueMovedElsewhereDoesNotOpen(t *testing.T) {
	r := newRig(t, nil)
	deltas := domain.DeltaStreamKey("s1", "a1")
	_, err := r.store.AppendStream(ctx, deltas, nil, map[string]string{"text": "secret"}, domain.AppendOpts{}, t0)
	require.NoError(t, err)
	sealed := raw(t, r.inner, deltas)[0].Fields["text"]

	// the entry sealed in place is read past; only the moved copy is read
	after := map[domain.Key]domain.StreamID{deltas: raw(t, r.inner, deltas)[0].ID}
	cases := map[string]struct {
		key    domain.Key
		fields map[string]string
	}{
		"another field":   {deltas, map[string]string{"payload": sealed}},
		"another agent":   {domain.DeltaStreamKey("s1", "a2"), map[string]string{"text": sealed}},
		"another session": {domain.DeltaStreamKey("s2", "a1"), map[string]string{"text": sealed}},
		"another stream":  {domain.OutboxStreamKey("s1", "a1"), map[string]string{"text": sealed}},
	}
	for name, c := range cases {
		_, err := r.inner.AppendStream(ctx, c.key, nil, c.fields, domain.AppendOpts{}, t0)
		require.NoError(t, err, name)
		_, err = r.store.ReadStreams(ctx, []domain.StreamRead{{Key: c.key, After: after[c.key]}}, 10, false, t0)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeContentOpen) || domain.HasCode(err, domain.CodeContentScope), "%s: %v", name, err)
	}
	// the same value moved between two hash fields
	require.NoError(t, r.store.HashSet(ctx, domain.KVKey("s1", "a1"), "one", "secret", 0, t0))
	one, _, err := r.inner.HashGet(ctx, domain.KVKey("s1", "a1"), "one", t0)
	require.NoError(t, err)
	require.NoError(t, r.inner.HashSet(ctx, domain.KVKey("s1", "a1"), "two", one, 0, t0))
	_, _, err = r.store.HashGet(ctx, domain.KVKey("s1", "a1"), "two", t0)
	assert.True(t, domain.HasCode(err, domain.CodeContentOpen), "%v", err)
}

// A value sealed under another partition's scope than the session row's is
// refused when read (D4: the scope the value names is checked against the
// row), and a partition's destroyed key leaves its content unreadable.
func TestTheRowDecidesTheScope(t *testing.T) {
	rows := map[string]domain.Session{"s2": {ID: "s2", App: "app", Partition: "p2"}}
	r := newRig(t, rows)
	d1, d2 := domain.DeltaStreamKey("s1", "a1"), domain.DeltaStreamKey("s2", "a1")
	_, err := r.store.AppendStream(ctx, d1, nil, map[string]string{"text": "one"}, domain.AppendOpts{}, t0)
	require.NoError(t, err)
	_, err = r.store.AppendStream(ctx, d2, nil, map[string]string{"text": "two"}, domain.AppendOpts{}, t0)
	require.NoError(t, err)
	assert.True(t, strings.Contains(raw(t, r.inner, d1)[0].Fields["text"], "p1"), "s1 is sealed under partition p1's key id")
	assert.True(t, strings.Contains(raw(t, r.inner, d2)[0].Fields["text"], "p2"), "s2 under p2's")

	// the row moves to another partition: what was sealed under the old scope is refused
	rows["s1"] = domain.Session{ID: "s1", App: "app", Partition: "p2"}
	_, err = r.store.ReadStreams(ctx, []domain.StreamRead{{Key: d1}}, 10, false, t0)
	assert.True(t, domain.HasCode(err, domain.CodeContentScope) || domain.HasCode(err, domain.CodeContentOpen), "%v", err)
	delete(rows, "s1")

	require.NoError(t, r.Fake.Destroy(ctx, domain.PartitionScope("app", "p2")))
	r.Clock.Advance(time.Hour) // past the cipher's key cache
	_, err = r.store.ReadStreams(ctx, []domain.StreamRead{{Key: d2}}, 10, false, t0)
	assert.True(t, domain.HasCode(err, "not_found.cipher_key"), "an erased partition's content is gone by its key: %v", err)
	_, err = r.store.ReadStreams(ctx, []domain.StreamRead{{Key: d1}}, 10, false, t0)
	require.NoError(t, err, "another partition's is readable")
}

// The delta path states its scope: AppendStreamIn reads no session row, and
// the entry opens through a reader that does.
func TestTheDeltaPathReadsNoRow(t *testing.T) {
	r := newRig(t, nil)
	key := domain.DeltaStreamKey("s1", "a1")
	scope, err := r.store.SessionScope(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, domain.PartitionScope("app", "p1"), scope)
	before := r.rows.n.Load()
	for i := 0; i < 50; i++ {
		_, err := r.store.AppendStreamIn(ctx, scope, key, nil, map[string]string{"text": fmt.Sprintf("tok%d", i), "epoch": "1"}, domain.AppendOpts{MaxLen: 1000}, t0)
		require.NoError(t, err)
	}
	assert.Equal(t, before, r.rows.n.Load(), "fifty tokens read the session row not once")
	es := raw(t, r.store, key)
	require.Len(t, es, 50)
	assert.Equal(t, "tok49", es[49].Fields["text"])
	assert.True(t, domain.IsSealed(raw(t, r.inner, key)[0].Fields["text"]))
}

// The sweeper and the pump write for every session and a reader reads
// across them: an all-sessions backlog of many streams in three partitions is
// opened each under its own scope, with one session row read per session, not
// per entry.
func TestAnAllSessionsBacklogOpensEachUnderItsOwnScope(t *testing.T) {
	rows := map[string]domain.Session{}
	var reads []domain.StreamRead
	const sessions, perStream = 30, 20
	for i := 0; i < sessions; i++ {
		id := fmt.Sprintf("s%02d", i)
		rows[id] = domain.Session{ID: id, App: "app", Partition: fmt.Sprintf("p%d", i%3)}
		reads = append(reads, domain.StreamRead{Key: domain.OutboxStreamKey(id, "root")})
	}
	r := newRig(t, rows)
	for i := 0; i < sessions; i++ {
		id := fmt.Sprintf("s%02d", i)
		for j := 1; j <= perStream; j++ {
			_, err := r.store.AppendStream(ctx, domain.OutboxStreamKey(id, "root"), &domain.StreamID{Major: int64(j)},
				map[string]string{"kind": "reply", "payload": fmt.Sprintf(`{"text":"%s says %d"}`, id, j)}, domain.AppendOpts{}, t0)
			require.NoError(t, err)
		}
	}
	before := r.rows.n.Load()
	batches, err := r.store.ReadStreams(ctx, reads, perStream, false, t0)
	require.NoError(t, err)
	require.Len(t, batches, sessions)
	for _, b := range batches {
		require.Len(t, b.Entries, perStream)
		for j, e := range b.Entries {
			assert.Equal(t, fmt.Sprintf(`{"text":"%s says %d"}`, b.Key.Session, j+1), e.Fields["payload"])
		}
	}
	assert.Equal(t, int64(sessions), r.rows.n.Load()-before, "one row read per session, not per entry")
	// each stream is sealed under its own partition's key
	scopes := map[string]bool{}
	for i := 0; i < sessions; i++ {
		e := raw(t, r.inner, domain.OutboxStreamKey(fmt.Sprintf("s%02d", i), "root"))[0]
		p, err := domain.ParseSealed(e.Fields["payload"])
		require.NoError(t, err)
		assert.Equal(t, domain.PartitionScope("app", fmt.Sprintf("p%d", i%3)), p.Scope)
		scopes[string(p.Scope)] = true
	}
	assert.Len(t, scopes, 3)
}

// A key service that cannot be reached refuses the write, retryably, and the
// stream gains nothing: a half-sealed entry never lands. A read of what is
// already stored fails the same way, never as an empty answer.
func TestACipherThatFailsRefusesAndWritesNothing(t *testing.T) {
	r := newRig(t, nil)
	key := domain.DeltaStreamKey("s1", "a1")
	r.Fake.SetDown(true)
	_, err := r.store.AppendStream(ctx, key, nil, map[string]string{"text": "x", "epoch": "1"}, domain.AppendOpts{}, t0)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCipherUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	info, err := r.inner.StreamInfo(ctx, key, t0)
	require.NoError(t, err)
	assert.Zero(t, info.Length, "nothing was appended")
	require.Error(t, r.store.HashSet(ctx, domain.KVKey("s1", "a1"), "f", "v", 0, t0))
	require.Error(t, r.store.Set(ctx, domain.ContextKey("s1", "a1"), []byte("v"), 0, t0))
	all, err := r.inner.HashGetAll(ctx, domain.KVKey("s1", "a1"), t0)
	require.NoError(t, err)
	assert.Empty(t, all)

	r.Fake.SetDown(false)
	_, err = r.store.AppendStream(ctx, key, nil, map[string]string{"text": "x"}, domain.AppendOpts{}, t0)
	require.NoError(t, err)
	r.Clock.Advance(time.Hour)
	r.Fake.SetDown(true)
	_, err = r.store.ReadStreams(ctx, []domain.StreamRead{{Key: key}}, 10, false, t0)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCipherUnavailable), "%v", err)
}

// A session row the store cannot read refuses the read and the write
// (not_found.session), never answers with unopened or unsealed content.
func TestAMissingSessionRowFailsTheCall(t *testing.T) {
	r := newRig(t, nil)
	inner := memory.NewEphemeralStore()
	missing := ephemeral.Seal(inner, domain.ModuleSealer{Cipher: r.Cipher, Sessions: noSessions{}})
	_, err := missing.AppendStream(ctx, domain.DeltaStreamKey("gone", "a1"), nil, map[string]string{"text": "x"}, domain.AppendOpts{}, t0)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	// a stream with nothing sealed to write needs no row
	_, err = missing.AppendStream(ctx, domain.DeltaStreamKey("gone", "a1"), nil, map[string]string{"kind": "ping"}, domain.AppendOpts{}, t0)
	require.NoError(t, err)
}

type noSessions struct{}

func (noSessions) GetSession(context.Context, string) (domain.Session, error) {
	return domain.Session{}, domain.NotFound("session", "gone")
}
