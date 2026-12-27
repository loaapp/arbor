package artifact_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/artifact"
	"github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/artifacttest"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/store/localfs"
	"github.com/loaapp/arbor/store/memory"
)

var (
	ctx = context.Background()
	t0  = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	vale   = domain.PartitionScope("rpg", "vale")
	moor   = domain.PartitionScope("rpg", "moor")
	rpgApp = domain.AppScope("rpg")
)

// placed is the test's placement: a module's home by the node's own rules,
// every other name a session of the rpg app's vale partition, except the
// names in other (a session of another partition).
type placed struct{ other map[string]domain.ScopeKey }

func (p placed) ScopeOf(_ context.Context, home string) (domain.ScopeKey, bool, error) {
	if strings.Contains(home, "~") {
		// the contract suite names a partition "vale/north", which no scope
		// admits: it is another partition here
		if sc, sealed, err := artifact.ModuleHomeScope(home); err == nil || !domain.HasCode(err, domain.CodeContentHome) {
			return sc, sealed, err
		}
		return domain.PartitionScope("rpg", "other"), true, nil
	}
	if s, ok := p.other[home]; ok {
		return s, true, nil
	}
	return vale, true, nil
}

type rig struct {
	fake   *ciphertest.Fake
	c      *cipher.Cipher
	inner  domain.ArtifactStore
	store  *artifact.Store
	placed placed
}

// refOf is the ref the sealed store names data in home by: "art_" and the
// keyed digest under the home's scope.
func (r *rig) refOf(home string, data []byte) string {
	sc, _, err := r.placed.ScopeOf(ctx, home)
	if err != nil {
		panic(err)
	}
	d, err := r.c.Digest(ctx, sc, data)
	if err != nil {
		panic(err)
	}
	return "art_" + d
}

func newRig(inner domain.ArtifactStore, other map[string]domain.ScopeKey) *rig {
	clock := ciphertest.NewClock(t0)
	fake := ciphertest.NewFake(clock)
	c := cipher.New(fake, clock)
	return &rig{fake: fake, c: c, inner: inner, store: artifact.Seal(inner, c, placed{other}), placed: placed{other}}
}

func localStore(t *testing.T) (*localfs.ArtifactStore, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := localfs.NewArtifactStore(dir, memory.NewIDGen("tmp"))
	require.NoError(t, err)
	return s, dir
}

// The contract every ArtifactStore passes, through the sealing decorator,
// over the memory store and the local directory.
func TestTheSealedStorePassesTheContractOnMemory(t *testing.T) {
	r := newRig(memory.NewArtifactStore(), nil)
	artifacttest.RunKeyed(t, func(*testing.T) domain.ArtifactStore {
		r = newRig(memory.NewArtifactStore(), nil)
		return r.store
	}, func(h string, d []byte) string { return r.refOf(h, d) })
}

func TestTheSealedStorePassesTheContractOnLocalFS(t *testing.T) {
	var r *rig
	artifacttest.RunKeyed(t, func(t *testing.T) domain.ArtifactStore {
		s, _ := localStore(t)
		r = newRig(s, nil)
		return r.store
	}, func(h string, d []byte) string { return r.refOf(h, d) })
}

func TestTheSealedStorePassesTheFaultsOnMemory(t *testing.T) {
	var r *rig
	artifacttest.RunFaultsKeyed(t, func(*testing.T) (domain.ArtifactStore, func(bool)) {
		inner := memory.NewArtifactStore()
		r = newRig(inner, nil)
		return r.store, inner.Unavailable
	}, func(h string, d []byte) string { return r.refOf(h, d) })
}

func TestTheSealedStorePassesTheFaultsOnLocalFS(t *testing.T) {
	var r *rig
	artifacttest.RunFaultsKeyed(t, func(t *testing.T) (domain.ArtifactStore, func(bool)) {
		root := filepath.Join(t.TempDir(), "artifacts")
		s, err := localfs.NewArtifactStore(root, memory.NewIDGen("tmp"))
		require.NoError(t, err)
		r = newRig(s, nil)
		return r.store, func(failing bool) {
			if failing {
				require.NoError(t, os.Rename(root, root+".away"))
				require.NoError(t, os.WriteFile(root, []byte("not a directory"), 0o644))
				return
			}
			require.NoError(t, os.Remove(root))
			require.NoError(t, os.Rename(root+".away", root))
		}
	}, func(h string, d []byte) string { return r.refOf(h, d) })
}

func randBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	_, err := io.ReadFull(rand.Reader, b)
	require.NoError(t, err)
	return b
}

// What is on disk holds no plaintext: not the blob's, not its description's.
func TestARawBlobOnDiskHoldsNoPlaintext(t *testing.T) {
	inner, dir := localStore(t)
	r := newRig(inner, nil)
	secret := []byte("PLANT-the-customers-card-number 4111 1111 1111 1111 PLANT-end")
	big := append(bytes.Repeat([]byte("PLANT-filler "), 50), secret...)
	a, err := r.store.Put(ctx, "s1", "text/plain", big, "agent", t0)
	require.NoError(t, err)
	require.NoError(t, r.store.SetDescription(ctx, "s1", a.Ref, "PLANT-description of a card"))
	for _, h := range []string{"artifacts~rpg~p~vale", "artifacts~rpg~app", "quality~rpg~prefixes", "coding~rpg~outputs"} {
		_, err := r.store.Put(ctx, h, "text/plain", big, "agent", t0)
		require.NoError(t, err, h)
	}

	files := 0
	require.NoError(t, filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		files++
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.NotContains(t, string(b), "PLANT", "%s holds plaintext", path)
		return nil
	}))
	assert.Equal(t, 10, files, "five homes, a blob and its record each")

	// the record keeps what is control in clear: the mime, the length, the creator
	st, err := inner.Stat(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, "text/plain", st.Mime)
	assert.EqualValues(t, len(big), st.Bytes)
	assert.Equal(t, "agent", st.CreatedBy)
	assert.True(t, domain.IsSealed(st.Description))

	got, data, err := r.store.Get(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, big, data)
	assert.Equal(t, "PLANT-description of a card", got.Description)
}

// A store that seals refuses a blob that is not sealed, and a record whose
// description is not.
func TestAnUnsealedBlobIsRefused(t *testing.T) {
	inner := memory.NewArtifactStore()
	r := newRig(inner, nil)
	a, err := inner.Put(ctx, "s1", "text/plain", []byte("plain bytes"), "agent", t0)
	require.NoError(t, err)
	_, _, err = r.store.Get(ctx, "s1", a.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
	_, err = r.store.GetRange(ctx, "s1", a.Ref, 0, 4)
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)

	require.NoError(t, inner.SetDescription(ctx, "s1", a.Ref, "plain description"))
	_, err = r.store.Stat(ctx, "s1", a.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
}

// tamper replaces what is stored under ref with the bytes mutate makes of
// them, keeping the record.
func tamper(t *testing.T, inner domain.ArtifactStore, home, ref string, mutate func([]byte) []byte) {
	t.Helper()
	rec, raw, err := inner.Get(ctx, home, ref)
	require.NoError(t, err)
	ok, err := inner.Delete(ctx, home, ref)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = inner.PutNamed(ctx, rec, mutate(append([]byte(nil), raw...)))
	require.NoError(t, err)
}

// A truncated, reordered, extended, flipped or swapped blob does not open,
// whole or by range.
func TestATamperedBlobIsRefused(t *testing.T) {
	const seg = 1000
	for name, mutate := range map[string]func(raw []byte, hdr int) []byte{
		"truncated in a segment": func(raw []byte, _ int) []byte { return raw[:len(raw)-500] },
		"truncated at a segment": func(raw []byte, hdr int) []byte { return raw[:hdr+2*(seg+16)] },
		"extended":               func(raw []byte, _ int) []byte { return append(raw, make([]byte, 40)...) },
		"a byte flipped": func(raw []byte, hdr int) []byte {
			raw[hdr+seg+16+3] ^= 1
			return raw
		},
		"segments swapped": func(raw []byte, hdr int) []byte {
			a := append([]byte(nil), raw[hdr:hdr+seg+16]...)
			copy(raw[hdr:], raw[hdr+seg+16:hdr+2*(seg+16)])
			copy(raw[hdr+seg+16:], a)
			return raw
		},
		"a segment dropped": func(raw []byte, hdr int) []byte {
			return append(raw[:hdr+seg+16], raw[hdr+2*(seg+16):]...)
		},
		"a segment repeated": func(raw []byte, hdr int) []byte {
			out := append([]byte(nil), raw[:hdr+seg+16]...)
			out = append(out, raw[hdr:hdr+seg+16]...)
			return append(out, raw[hdr+seg+16:]...)
		},
		"the header cut off": func(raw []byte, hdr int) []byte { return raw[hdr:] },
	} {
		t.Run(name, func(t *testing.T) {
			inner := memory.NewArtifactStore()
			r := newRig(inner, nil)
			r.c.SegmentSize = seg
			data := randBytes(t, 5*seg+300)
			a, err := r.store.Put(ctx, "s1", "application/octet-stream", data, "agent", t0)
			require.NoError(t, err)
			_, raw, err := inner.Get(ctx, "s1", a.Ref)
			require.NoError(t, err)
			hdr := len(raw) - (5*(seg+16) + 300 + 16)
			tamper(t, inner, "s1", a.Ref, func(b []byte) []byte { return mutate(b, hdr) })

			_, _, err = r.store.Get(ctx, "s1", a.Ref)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, domain.CodeContentOpen) || domain.HasCode(err, domain.CodeContentUnsealed) || domain.HasCode(err, domain.CodeContentFormat), "%v", err)
			_, err = r.store.GetRange(ctx, "s1", a.Ref, seg+10, 20)
			require.Error(t, err, "a range read refuses it too")
		})
	}
}

// A blob moved under another ref, or into another tenant's home, does not
// open: the ref is in the blob's key and its scope in its header.
func TestASwappedBlobIsRefused(t *testing.T) {
	inner := memory.NewArtifactStore()
	r := newRig(inner, map[string]domain.ScopeKey{"m1": moor})
	one, err := r.store.Put(ctx, "s1", "text/plain", []byte("the first document"), "agent", t0)
	require.NoError(t, err)
	two, err := r.store.Put(ctx, "s1", "text/plain", []byte("the second document"), "agent", t0)
	require.NoError(t, err)

	// one's bytes under two's ref
	_, rawOne, err := inner.Get(ctx, "s1", one.Ref)
	require.NoError(t, err)
	tamper(t, inner, "s1", two.Ref, func([]byte) []byte { return rawOne })
	_, _, err = r.store.Get(ctx, "s1", two.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeContentOpen), "another ref's blob: %v", err)

	// tenant A's blob pasted into tenant B's home
	_, err = inner.PutNamed(ctx, domain.Artifact{Ref: one.Ref, SessionID: "m1", Mime: "text/plain", Bytes: one.Bytes, CreatedBy: "agent", CreatedAt: t0}, rawOne)
	require.NoError(t, err)
	_, _, err = r.store.Get(ctx, "m1", one.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeContentScope), "another partition's blob: %v", err)
	_, err = r.store.GetRange(ctx, "m1", one.Ref, 0, 4)
	assert.True(t, domain.HasCode(err, domain.CodeContentScope), "%v", err)
}

func TestADestroyedKeyMakesAReadFail(t *testing.T) {
	r := newRig(memory.NewArtifactStore(), nil)
	a, err := r.store.Put(ctx, "s1", "text/plain", []byte("a document"), "agent", t0)
	require.NoError(t, err)
	require.NoError(t, r.store.SetDescription(ctx, "s1", a.Ref, "its description"))
	other, err := r.store.Put(ctx, "m1", "text/plain", []byte("another tenant's document"), "agent", t0)
	require.NoError(t, err)
	_ = other

	require.NoError(t, r.c.Destroy(ctx, vale))
	_, _, err = r.store.Get(ctx, "s1", a.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "%v", err)
	_, err = r.store.GetRange(ctx, "s1", a.Ref, 0, 3)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "%v", err)
	_, err = r.store.Stat(ctx, "s1", a.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "its description is sealed under the same key: %v", err)
	// the digest key went with the scope: the same bytes put again have a
	// new ref under the scope's fresh keys, and the old ref stays unreadable
	again, err := r.store.Put(ctx, "s1", "text/plain", []byte("a document"), "agent", t0)
	require.NoError(t, err)
	assert.NotEqual(t, a.Ref, again.Ref, "the destroyed digest key cannot be told to name the same bytes")
	_, _, err = r.store.Get(ctx, "s1", a.Ref)
	assert.Error(t, err, "the old blob does not open under the fresh key")
}

// A key service that is down is a retryable refusal, not a corrupt blob.
func TestAKeyServiceThatIsDownIsUnavailable(t *testing.T) {
	r := newRig(memory.NewArtifactStore(), nil)
	a, err := r.store.Put(ctx, "s1", "text/plain", []byte("a document"), "agent", t0)
	require.NoError(t, err)
	r.c = cipher.New(r.fake, ciphertest.NewClock(t0)) // no keys cached
	r.store = artifact.Seal(r.inner, r.c, placed{})
	r.fake.SetDown(true)
	_, _, err = r.store.Get(ctx, "s1", a.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeCipherUnavailable), "%v", err)
	_, err = r.store.Put(ctx, "s1", "text/plain", []byte("another"), "agent", t0)
	assert.True(t, domain.HasCode(err, domain.CodeCipherUnavailable), "%v", err)
}

// ranging counts the bytes the store beneath is asked for.
type ranging struct {
	domain.ArtifactStore
	read, calls, gets, copies atomic.Int64
}

func (r *ranging) GetRange(ctx context.Context, home, ref string, off, n int64) (domain.ArtifactRange, error) {
	g, err := r.ArtifactStore.GetRange(ctx, home, ref, off, n)
	r.read.Add(int64(len(g.Data)))
	r.calls.Add(1)
	return g, err
}

func (r *ranging) Get(ctx context.Context, home, ref string) (domain.Artifact, []byte, error) {
	r.gets.Add(1)
	return r.ArtifactStore.Get(ctx, home, ref)
}

func (r *ranging) Copy(ctx context.Context, from, to, ref string) error {
	r.copies.Add(1)
	return r.ArtifactStore.Copy(ctx, from, to, ref)
}

// A range read decrypts, and asks the store for, only the segments it spans
// (and the header and the last segment, which proves the blob whole).
func TestARangeReadTouchesOnlyItsSegments(t *testing.T) {
	cnt := &ranging{ArtifactStore: memory.NewArtifactStore()}
	r := newRig(cnt, nil) // 1 MiB segments
	data := randBytes(t, 6<<20+12345)
	a, err := r.store.Put(ctx, "s1", "application/octet-stream", data, "agent", t0)
	require.NoError(t, err)

	cnt.read.Store(0)
	g, err := r.store.GetRange(ctx, "s1", a.Ref, 2<<20+100, 50)
	require.NoError(t, err)
	assert.Equal(t, data[2<<20+100:2<<20+150], g.Data)
	assert.EqualValues(t, len(data), g.Total, "the total is the plaintext's")
	assert.EqualValues(t, len(data), g.Artifact.Bytes)
	assert.Less(t, cnt.read.Load(), int64(2*(1<<20)+4096), "the header, the last segment and one more: not the %d bytes of the blob", len(data))
	assert.Greater(t, cnt.read.Load(), int64(1<<20), "the last segment is read to prove the blob whole")

	// across a segment boundary, and the tail
	g, err = r.store.GetRange(ctx, "s1", a.Ref, 3<<20-10, 20)
	require.NoError(t, err)
	assert.Equal(t, data[3<<20-10:3<<20+10], g.Data)
	g, err = r.store.GetRange(ctx, "s1", a.Ref, int64(len(data))-5, 100)
	require.NoError(t, err)
	assert.Equal(t, data[len(data)-5:], g.Data)
	g, err = r.store.GetRange(ctx, "s1", a.Ref, int64(len(data)), 10)
	require.NoError(t, err)
	assert.Empty(t, g.Data)
	assert.EqualValues(t, len(data), g.Total)
}

// A copy inside one scope stays inside the store, bytes as they are; one
// across scopes is read, opened, sealed under the destination's scope and
// written, so it outlives its source's key and dies with its own.
func TestCopyRules(t *testing.T) {
	cnt := &ranging{ArtifactStore: memory.NewArtifactStore()}
	r := newRig(cnt, map[string]domain.ScopeKey{"fork": vale, "elsewhere": moor})
	data := []byte("a document the fork owns")
	a, err := r.store.Put(ctx, "s1", "text/plain", data, "agent", t0)
	require.NoError(t, err)
	require.NoError(t, r.store.SetDescription(ctx, "s1", a.Ref, "its description"))

	// same scope: in the store, the sealed bytes as they are
	require.NoError(t, r.store.Copy(ctx, "s1", "fork", a.Ref))
	assert.EqualValues(t, 1, cnt.copies.Load())
	assert.EqualValues(t, 0, cnt.gets.Load(), "no bytes pass through the node")
	_, rawFrom, err := cnt.ArtifactStore.Get(ctx, "s1", a.Ref)
	require.NoError(t, err)
	_, rawTo, err := cnt.ArtifactStore.Get(ctx, "fork", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, rawFrom, rawTo)
	got, b, err := r.store.Get(ctx, "fork", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, data, b)
	assert.Equal(t, "its description", got.Description)
	assert.Equal(t, "fork", got.SessionID)

	// another scope: refused. A blob's ref is the keyed digest under its
	// own scope, so the destination could not hold it under the same ref;
	// the caller reads it and puts it there, and gets the destination's ref
	err = r.store.Copy(ctx, "s1", "elsewhere", a.Ref)
	assert.True(t, domain.HasCode(err, "conflict.content_scope"), "%v", err)
	assert.EqualValues(t, 1, cnt.copies.Load(), "no further in-store copy")
	_, err = cnt.ArtifactStore.Stat(ctx, "elsewhere", a.Ref)
	assert.True(t, domain.HasCode(err, "not_found"), "and nothing is left there: %v", err)
	moved, err := r.store.Put(ctx, "elsewhere", "text/plain", data, "agent", t0)
	require.NoError(t, err)
	assert.NotEqual(t, a.Ref, moved.Ref, "the same bytes in another scope are another ref")
	require.NoError(t, r.c.Destroy(ctx, vale))
	_, b, err = r.store.Get(ctx, "elsewhere", moved.Ref)
	require.NoError(t, err, "the other scope's blob outlives the first scope's key")
	assert.Equal(t, data, b)
	_, _, err = r.store.Get(ctx, "s1", a.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "%v", err)

	err = r.store.Copy(ctx, "s1", "elsewhere", "art_nope")
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

// A copy between a sealed home and a clear one is refused, and a clear
// home is stored as it is.
func TestAClearHomeIsNotSealed(t *testing.T) {
	inner := memory.NewArtifactStore()
	r := newRig(inner, nil)
	home := "catalog~rpg~packages"
	tgz := []byte("PLANT-code a tarball")
	a, err := r.store.Put(ctx, home, "application/gzip", tgz, "ci", t0)
	require.NoError(t, err)
	_, raw, err := inner.Get(ctx, home, a.Ref)
	require.NoError(t, err)
	assert.Equal(t, tgz, raw)
	_, got, err := r.store.Get(ctx, home, a.Ref)
	require.NoError(t, err)
	assert.Equal(t, tgz, got)
	g, err := r.store.GetRange(ctx, home, a.Ref, 6, 4)
	require.NoError(t, err)
	assert.Equal(t, "code", string(g.Data))

	s, err := r.store.Put(ctx, "s1", "text/plain", []byte("session content"), "agent", t0)
	require.NoError(t, err)
	assert.True(t, domain.HasCode(r.store.Copy(ctx, "s1", home, s.Ref), "conflict.content_scope"))
	assert.True(t, domain.HasCode(r.store.Copy(ctx, home, "s1", a.Ref), "conflict.content_scope"))
}

// A home no scope is placed on is refused: no key is guessed.
func TestAHomeWithNoPlacementIsRefused(t *testing.T) {
	r := artifact.Seal(memory.NewArtifactStore(), cipher.New(ciphertest.NewFake(ciphertest.NewClock(t0)), ciphertest.NewClock(t0)), artifact.HomeScopes(noSessions{}))
	_, err := r.Put(ctx, "mystery~rpg~x", "text/plain", []byte("x"), "a", t0)
	assert.True(t, domain.HasCode(err, domain.CodeContentHome), "%v", err)
	_, err = r.Put(ctx, "artifacts~rpg~elsewhere", "text/plain", []byte("x"), "a", t0)
	assert.True(t, domain.HasCode(err, domain.CodeContentHome), "%v", err)
	_, err = r.Put(ctx, "artifacts~~app", "text/plain", []byte("x"), "a", t0)
	assert.True(t, domain.HasCode(err, domain.CodeContentHome), "%v", err)
	_, err = r.Put(ctx, "artifacts~rpg~p~vale%2Fnorth", "text/plain", []byte("x"), "a", t0)
	assert.True(t, domain.HasCode(err, domain.CodeContentHome), "a partition holds no '/': %v", err)
	_, err = r.Put(ctx, "ghost", "text/plain", []byte("x"), "a", t0)
	assert.True(t, domain.HasCode(err, "not_found.session"), "a session home needs its session: %v", err)
}

type noSessions struct{}

func (noSessions) GetSession(context.Context, string) (domain.Session, error) {
	return domain.Session{}, domain.NotFound("session", "ghost")
}

type sessions map[string]domain.Session

func (s sessions) GetSession(_ context.Context, id string) (domain.Session, error) {
	if ses, ok := s[id]; ok {
		return ses, nil
	}
	return domain.Session{}, domain.NotFound("session", id)
}

func TestTheHomesAreFullyPlaced(t *testing.T) {
	sc := artifact.HomeScopes(sessions{
		"rpg.1":    {ID: "rpg.1", App: "rpg", Partition: "vale"},
		"rpg.2":    {ID: "rpg.2", App: "rpg"},
		"rpg.fork": {ID: "rpg.fork", App: "rpg", Partition: "vale", OriginApp: "rpg", OriginPartition: "vale"},
		"imp.1":    {ID: "imp.1", App: "rpg", Partition: "new", OriginApp: "old", OriginPartition: "p1"},
	})
	for home, want := range map[string]domain.ScopeKey{
		"rpg.1":                vale,
		"rpg.2":                rpgApp,
		"rpg.fork":             vale,
		"imp.1":                domain.PartitionScope("old", "p1"),
		"artifacts~rpg~p~vale": vale,
		"artifacts~rpg~app":    rpgApp,
		"quality~rpg~prefixes": rpgApp,
		"coding~rpg~outputs":   rpgApp,
	} {
		got, sealed, err := sc.ScopeOf(ctx, home)
		require.NoError(t, err, home)
		assert.True(t, sealed, home)
		assert.Equal(t, want, got, home)
	}
	_, sealed, err := sc.ScopeOf(ctx, "catalog~rpg~packages")
	require.NoError(t, err)
	assert.False(t, sealed, "code is not sealed")
}

// An upload may be sealed under its uploader's key (uploads.seal_under:
// participant): reads find it by the creator, erasing the participant
// destroys the key and the file answers not_found.cipher_key while its
// record, the partition's other blobs and the derived text stay.
func TestAnUploadSealedUnderTheParticipantsKey(t *testing.T) {
	inner := memory.NewArtifactStore()
	r := newRig(inner, nil)
	ana := domain.ParticipantScope("rpg", "okta|ana")
	bob := domain.ParticipantScope("rpg", "okta|bob")
	file := []byte("ana's passport scan")
	up, err := r.store.PutUnder(ctx, ana, "s1", "image/png", file, "okta|ana", t0)
	require.NoError(t, err)
	assert.EqualValues(t, len(file), up.Bytes)
	shared, err := r.store.Put(ctx, "s1", "text/plain", []byte("the partition's own document"), "agent", t0)
	require.NoError(t, err)
	require.NoError(t, r.store.SetDescription(ctx, "s1", up.Ref, "a scan of a passport"))

	_, b, err := r.store.Get(ctx, "s1", up.Ref)
	require.NoError(t, err)
	assert.Equal(t, file, b)
	g, err := r.store.GetRange(ctx, "s1", up.Ref, 6, 8)
	require.NoError(t, err)
	assert.Equal(t, "passport", string(g.Data))

	// a copy inside the app and partition keeps it under the participant's key
	require.NoError(t, r.store.Copy(ctx, "s1", "fork", up.Ref))
	_, b, err = r.store.Get(ctx, "fork", up.Ref)
	require.NoError(t, err)
	assert.Equal(t, file, b)

	// not another participant's, another app's, nor a clear home's
	_, err = r.store.PutUnder(ctx, domain.ParticipantScope("other", "okta|ana"), "s1", "image/png", []byte("x"), "okta|ana", t0)
	assert.True(t, domain.HasCode(err, domain.CodeContentScope), "%v", err)
	_, err = r.store.PutUnder(ctx, domain.AppScope("rpg"), "s1", "image/png", []byte("y"), "okta|ana", t0)
	assert.True(t, domain.HasCode(err, domain.CodeContentScope), "an app's key is not the home's: %v", err)
	_, err = r.store.PutUnder(ctx, ana, "catalog~rpg~packages", "image/png", []byte("z"), "okta|ana", t0)
	assert.True(t, domain.HasCode(err, domain.CodeContentScope), "%v", err)

	// the same bytes under another key are another ref, not a conflict and
	// not shared: nothing is comparable across scopes
	other, err := r.store.PutUnder(ctx, bob, "s1", "text/plain", []byte("the partition's own document"), "okta|bob", t0)
	require.NoError(t, err)
	assert.NotEqual(t, shared.Ref, other.Ref, "bob's upload of the partition's bytes is his own ref")
	_, b, err = r.store.Get(ctx, "s1", other.Ref)
	require.NoError(t, err)
	assert.Equal(t, "the partition's own document", string(b))
	assert.Len(t, mustList(t, r.store, "s1"), 3, "two refs for one plaintext: one per scope")
	again, err := r.store.PutUnder(ctx, ana, "s1", "image/png", file, "okta|ana", t0.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, up.Ref, again.Ref)
	assert.Equal(t, t0, again.CreatedAt, "the same upload by the same participant stores nothing")

	// the participant's erase
	require.NoError(t, r.c.Destroy(ctx, ana))
	_, _, err = r.store.Get(ctx, "s1", up.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "file removed: %v", err)
	_, _, err = r.store.Get(ctx, "fork", up.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "a copy of it too: %v", err)
	_, err = r.store.GetRange(ctx, "s1", up.Ref, 0, 4)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "%v", err)
	st, err := r.store.Stat(ctx, "s1", up.Ref)
	require.NoError(t, err, "the record stays: the transcript keeps its reference")
	assert.Equal(t, "a scan of a passport", st.Description, "derived text is the partition's")
	_, b, err = r.store.Get(ctx, "s1", shared.Ref)
	require.NoError(t, err)
	assert.Equal(t, "the partition's own document", string(b))
	ok, err := r.store.Delete(ctx, "s1", up.Ref)
	require.NoError(t, err)
	assert.True(t, ok, "the erase can still delete the object")
}

// The default upload is the partition's: its erase of the participant
// leaves it readable.
func TestAnUploadIsThePartitionsByDefault(t *testing.T) {
	r := newRig(memory.NewArtifactStore(), nil)
	up, err := r.store.Put(ctx, "s1", "image/png", []byte("a screenshot"), "okta|ana", t0)
	require.NoError(t, err)
	require.NoError(t, r.c.Destroy(ctx, domain.ParticipantScope("rpg", "okta|ana")))
	_, b, err := r.store.Get(ctx, "s1", up.Ref)
	require.NoError(t, err)
	assert.Equal(t, "a screenshot", string(b))
}

// A blob is sealed again at each put: the same plaintext twice in two homes
// shares no ciphertext (random nonces), though it shares a ref.
func mustList(t *testing.T, s domain.ArtifactStore, home string) []domain.Artifact {
	t.Helper()
	l, err := s.List(ctx, home)
	require.NoError(t, err)
	return l
}

func TestTheSamePlaintextSealsDifferently(t *testing.T) {
	inner := memory.NewArtifactStore()
	r := newRig(inner, nil)
	a, err := r.store.Put(ctx, "s1", "text/plain", []byte("same bytes"), "x", t0)
	require.NoError(t, err)
	b, err := r.store.Put(ctx, "s2", "text/plain", []byte("same bytes"), "x", t0)
	require.NoError(t, err)
	assert.Equal(t, a.Ref, b.Ref)
	assert.NotEqual(t, domain.ArtifactRef([]byte("same bytes")), a.Ref, "a ref is not the plain hash of the plaintext")
	_, ra, _ := inner.Get(ctx, "s1", a.Ref)
	_, rb, _ := inner.Get(ctx, "s2", b.Ref)
	assert.NotEqual(t, ra, rb)
}

// Two scopes hold one document under different refs, and nothing of one is
// readable or visible in the other; within a scope the same bytes are one
// blob, put again, stored once.
func TestRefsAreKeyedPerScope(t *testing.T) {
	inner := memory.NewArtifactStore()
	r := newRig(inner, map[string]domain.ScopeKey{"moor1": moor, "vale2": vale})
	doc := []byte("one document, two tenants")
	a, err := r.store.Put(ctx, "s1", "text/plain", doc, "u", t0)
	require.NoError(t, err)
	b, err := r.store.Put(ctx, "moor1", "text/plain", doc, "u", t0)
	require.NoError(t, err)
	assert.NotEqual(t, a.Ref, b.Ref, "two scopes, two refs")
	for _, ref := range []string{a.Ref, b.Ref} {
		assert.NotEqual(t, domain.ArtifactRef(doc), ref, "neither is the plain hash a holder of the file could compute")
	}
	// a tenant cannot ask the other's home for its ref
	_, _, err = r.store.Get(ctx, "moor1", a.Ref)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)

	// dedupe inside a scope, across homes of the scope too: one ref, one
	// object per home, the first record kept
	again, err := r.store.Put(ctx, "s1", "text/plain", doc, "other", t0.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, a, again)
	assert.Len(t, mustList(t, r.store, "s1"), 1)
	sib, err := r.store.Put(ctx, "vale2", "text/plain", doc, "u", t0)
	require.NoError(t, err)
	assert.Equal(t, a.Ref, sib.Ref, "a home of the same scope names it alike")

	// the digest key's erase renames what a scope holds: a new key, a new ref
	require.NoError(t, r.c.Destroy(ctx, moor))
	_, _, err = r.store.Get(ctx, "moor1", b.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "%v", err)
}

// PutNamed on a sealing store takes the ref of the plaintext under the
// home's scope and no other: a ref a caller computed (the plain hash, the
// other scope's, a made-up one) is refused, and what it would have named
// is not stored.
func TestPutNamedVerifiesTheRef(t *testing.T) {
	inner := memory.NewArtifactStore()
	r := newRig(inner, map[string]domain.ScopeKey{"moor1": moor})
	data := []byte("the bytes a caller names")
	rec := func(ref, home string) domain.Artifact {
		return domain.Artifact{Ref: ref, SessionID: home, Mime: "text/plain", Bytes: int64(len(data)), CreatedBy: "u", CreatedAt: t0}
	}
	for name, ref := range map[string]string{
		"the plain hash":        domain.ArtifactRef(data),
		"another scope's ref":   r.refOf("moor1", data),
		"a made-up ref":         "art_zero",
		"another document's":    r.refOf("s1", []byte("something else")),
		"the right digest, cut": r.refOf("s1", data)[:20],
	} {
		_, err := r.store.PutNamed(ctx, rec(ref, "s1"), data)
		assert.True(t, domain.HasCode(err, "conflict.content_ref"), "%s: %v", name, err)
		_, err = inner.Stat(ctx, "s1", ref)
		assert.True(t, domain.HasCode(err, "not_found"), "%s left an object: %v", name, err)
	}
	good := r.refOf("s1", data)
	got, err := r.store.PutNamed(ctx, rec(good, "s1"), data)
	require.NoError(t, err)
	assert.Equal(t, good, got.Ref)
	_, b, err := r.store.Get(ctx, "s1", good)
	require.NoError(t, err)
	assert.Equal(t, data, b)
	// and Put is the same name
	p, err := r.store.Put(ctx, "s1", "text/plain", data, "u", t0.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, good, p.Ref)
}
