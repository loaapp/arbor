// Package artifacttest is the contract test suite for domain.ArtifactStore.
package artifacttest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Factory builds a fresh, empty store for one test.
type Factory func(t *testing.T) domain.ArtifactStore

var (
	t0  = time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	ctx = context.Background()
)

// T0 is the suite's clock origin.
func T0() time.Time { return t0 }

// RefFunc is the ref a store names data by in home: what the store's Put
// returns. A plain store's is domain.ArtifactRef(data); a sealing store's
// is "art_" plus the keyed digest of the data under the home's scope.
type RefFunc func(home string, data []byte) string

// PlainRef is the ref of a store that names a blob by the SHA-256 of its
// bytes.
func PlainRef(_ string, data []byte) string { return domain.ArtifactRef(data) }

// Run executes the suite against stores built by f, which name blobs by
// the SHA-256 of their bytes and store under any ref a caller names
// (PutNamed).
func Run(t *testing.T, f Factory) {
	t.Helper()
	run(t, f, PlainRef, true)
}

// RunKeyed executes the suite against stores built by f that name blobs by
// refOf (a sealing store's keyed digest) and verify the ref PutNamed is
// given instead of trusting it: the caller-named PutNamed group is not run
// (that store's own tests hold its refusal).
func RunKeyed(t *testing.T, f Factory, refOf RefFunc) {
	t.Helper()
	run(t, f, refOf, false)
}

func run(t *testing.T, f Factory, refOf RefFunc, named bool) {
	t.Helper()
	groups := map[string]func(*testing.T, domain.ArtifactStore){
		"PutStatGet":          func(t *testing.T, s domain.ArtifactStore) { testPutStatGet(t, s, refOf) },
		"DedupeWithinSession": testDedupe,
		"SessionsAreIsolated": testIsolation,
		"Description":         testDescription,
		"ListOrder":           func(t *testing.T, s domain.ArtifactStore) { testList(t, s, refOf) },
		"DeleteSession":       testDelete,
		"DeleteOne":           testDeleteOne,
		"Validation":          testValidation,
		"Homes":               func(t *testing.T, s domain.ArtifactStore) { testHomes(t, s, refOf) },
		"Copy":                testCopy,
		"CopyMissingSource":   testCopyMissing,
		"CopyDoneContext":     testCopyDoneContext,
		"GetRange":            testGetRange,
		"Offer":               testOffer,
		"OfferRefusals":       testOfferRefusals,
		"CopyCarriesTheOffer": testCopyCarriesTheOffer,
	}
	if named {
		groups["PutNamed"] = testPutNamed
	}
	for name, fn := range groups {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

func testPutStatGet(t *testing.T, s domain.ArtifactStore, refOf RefFunc) {
	data := []byte(`{"domains":["a.com","b.com"]}`)
	a, err := s.Put(ctx, "s1", "application/json", data, "agent-1", t0)
	require.NoError(t, err)
	assert.Equal(t, refOf("s1", data), a.Ref)
	assert.True(t, len(a.Ref) > 10 && a.Ref[:4] == "art_")
	assert.Equal(t, "s1", a.SessionID)
	assert.Equal(t, "application/json", a.Mime)
	assert.EqualValues(t, len(data), a.Bytes)
	assert.Equal(t, "agent-1", a.CreatedBy)
	assert.Equal(t, t0, a.CreatedAt)
	assert.Empty(t, a.Description)

	st, err := s.Stat(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, a, st)

	got, b, err := s.Get(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, a, got)
	assert.Equal(t, data, b)

	// binary round-trips byte-exact
	bin := []byte{0x89, 'P', 'N', 'G', 0, 0xff, 0x10}
	img, err := s.Put(ctx, "s1", "image/png", bin, "client", t0)
	require.NoError(t, err)
	_, b, err = s.Get(ctx, "s1", img.Ref)
	require.NoError(t, err)
	assert.Equal(t, bin, b)

	_, err = s.Stat(ctx, "s1", "art_nope")
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)
	_, _, err = s.Get(ctx, "s1", "art_nope")
	assert.True(t, domain.HasCode(err, "not_found.artifact"))
}

func testDedupe(t *testing.T, s domain.ArtifactStore) {
	data := []byte("same bytes")
	first, err := s.Put(ctx, "s1", "text/plain", data, "agent-1", t0)
	require.NoError(t, err)
	again, err := s.Put(ctx, "s1", "text/plain", data, "agent-2", t0.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, first, again, "identical bytes in the same session return the original artifact")

	list, err := s.List(ctx, "s1")
	require.NoError(t, err)
	assert.Len(t, list, 1)
}

func testIsolation(t *testing.T, s domain.ArtifactStore) {
	data := []byte("shared content")
	a1, err := s.Put(ctx, "s1", "text/plain", data, "x", t0)
	require.NoError(t, err)
	a2, err := s.Put(ctx, "s2", "text/plain", data, "y", t0.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, a1.Ref, a2.Ref, "refs are content-addressed")
	assert.NotEqual(t, a1.CreatedAt, a2.CreatedAt, "but the artifacts are distinct per session")

	_, _, err = s.Get(ctx, "s3", a1.Ref)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "a ref is only resolvable in its own session")

	l1, err := s.List(ctx, "s1")
	require.NoError(t, err)
	l2, err := s.List(ctx, "s2")
	require.NoError(t, err)
	assert.Len(t, l1, 1)
	assert.Len(t, l2, 1)
	assert.Equal(t, "x", l1[0].CreatedBy)
	assert.Equal(t, "y", l2[0].CreatedBy)
}

func testDescription(t *testing.T, s domain.ArtifactStore) {
	a, err := s.Put(ctx, "s1", "image/png", []byte{1, 2, 3}, "client", t0)
	require.NoError(t, err)
	require.NoError(t, s.SetDescription(ctx, "s1", a.Ref, "screenshot of the DNS settings page"))
	st, err := s.Stat(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, "screenshot of the DNS settings page", st.Description)
	got, _, err := s.Get(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, st, got)

	err = s.SetDescription(ctx, "s1", "art_nope", "x")
	assert.True(t, domain.HasCode(err, "not_found.artifact"))
	err = s.SetDescription(ctx, "s2", a.Ref, "x")
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "wrong session")
}

func testList(t *testing.T, s domain.ArtifactStore, refOf RefFunc) {
	list, err := s.List(ctx, "s1")
	require.NoError(t, err)
	assert.Empty(t, list)

	_, err = s.Put(ctx, "s1", "text/plain", []byte("b"), "x", t0.Add(2*time.Second))
	require.NoError(t, err)
	_, err = s.Put(ctx, "s1", "text/plain", []byte("a"), "x", t0)
	require.NoError(t, err)
	_, err = s.Put(ctx, "s1", "text/plain", []byte("c"), "x", t0.Add(time.Second))
	require.NoError(t, err)
	list, err = s.List(ctx, "s1")
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, refOf("s1", []byte("a")), list[0].Ref, "oldest first")
	assert.Equal(t, refOf("s1", []byte("c")), list[1].Ref)
	assert.Equal(t, refOf("s1", []byte("b")), list[2].Ref)
}

func testDelete(t *testing.T, s domain.ArtifactStore) {
	a1, err := s.Put(ctx, "s1", "text/plain", []byte("1"), "x", t0)
	require.NoError(t, err)
	_, err = s.Put(ctx, "s1", "text/plain", []byte("2"), "x", t0)
	require.NoError(t, err)
	a3, err := s.Put(ctx, "s2", "text/plain", []byte("3"), "x", t0)
	require.NoError(t, err)

	n, err := s.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	_, _, err = s.Get(ctx, "s1", a1.Ref)
	assert.True(t, domain.HasCode(err, "not_found.artifact"))
	list, err := s.List(ctx, "s1")
	require.NoError(t, err)
	assert.Empty(t, list)
	_, _, err = s.Get(ctx, "s2", a3.Ref)
	require.NoError(t, err, "other session intact")

	n, err = s.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, 0, n, "idempotent")
	n, err = s.DeleteSession(ctx, "never-existed")
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

func testValidation(t *testing.T, s domain.ArtifactStore) {
	_, err := s.Put(ctx, "s1", "text/plain", nil, "x", t0)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams))
	de := domain.As(err)
	require.NotNil(t, de)
	require.Len(t, de.Details, 1)
	assert.Equal(t, "data", de.Details[0].Field)

	_, err = s.Put(ctx, "", "", []byte("x"), "x", t0)
	de = domain.As(err)
	require.NotNil(t, de)
	assert.Len(t, de.Details, 2, "session_id and mime")
}

// A named artifact shared across a partition or the app keeps its content
// under a home of the artifacts module's (artifacts.Home: a key no session
// id can be), which the store takes where it takes a session id: puts,
// reads and listings work there as in a session, a home is isolated from
// every session and every other home, deleting a session leaves homes
// alone, and DeleteSession on a home is its delete path.
func testHomes(t *testing.T, s domain.ArtifactStore, refOf RefFunc) {
	vale := "artifacts~rpg~p~vale%2Fnorth"
	app := "artifacts~rpg~app"
	sheet := []byte(`{"name":"Ana","hp":12}`)
	a, err := s.Put(ctx, vale, "application/json", sheet, "a1", t0)
	require.NoError(t, err)
	assert.Equal(t, refOf(vale, sheet), a.Ref)
	_, err = s.Put(ctx, app, "text/markdown", []byte("# Rules"), "operator:ops", t0)
	require.NoError(t, err)
	_, err = s.Put(ctx, "s1", "application/json", sheet, "a1", t0)
	require.NoError(t, err)

	got, data, err := s.Get(ctx, vale, a.Ref)
	require.NoError(t, err)
	assert.Equal(t, sheet, data)
	assert.Equal(t, "application/json", got.Mime)
	list, err := s.List(ctx, vale)
	require.NoError(t, err)
	require.Len(t, list, 1)
	_, _, err = s.Get(ctx, "artifacts~rpg~p~moor", a.Ref)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "another partition's home: %v", err)

	n, err := s.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	_, _, err = s.Get(ctx, vale, a.Ref)
	require.NoError(t, err, "a session's deletion leaves homes alone")
	list, err = s.List(ctx, app)
	require.NoError(t, err)
	assert.Len(t, list, 1)

	n, err = s.DeleteSession(ctx, vale)
	require.NoError(t, err, "a home is deleted as a session is")
	assert.Equal(t, 1, n)
	_, _, err = s.Get(ctx, vale, a.Ref)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)
	list, err = s.List(ctx, app)
	require.NoError(t, err)
	assert.Len(t, list, 1, "another home stays")
}

// Delete removes one artifact of a session and nothing else; one that is
// not there is no error, and a second call is a no-op.
func testDeleteOne(t *testing.T, s domain.ArtifactStore) {
	a, err := s.Put(ctx, "s1", "text/plain", []byte("one"), "x", t0)
	require.NoError(t, err)
	b, err := s.Put(ctx, "s1", "text/plain", []byte("two"), "x", t0)
	require.NoError(t, err)
	other, err := s.Put(ctx, "s2", "text/plain", []byte("one"), "x", t0)
	require.NoError(t, err)

	ok, err := s.Delete(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.True(t, ok)
	_, err = s.Stat(ctx, "s1", a.Ref)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
	_, err = s.Stat(ctx, "s1", b.Ref)
	assert.NoError(t, err, "the other artifact of the session stays")
	_, err = s.Stat(ctx, "s2", other.Ref)
	assert.NoError(t, err, "the same bytes in another session stay")
	list, err := s.List(ctx, "s1")
	require.NoError(t, err)
	assert.Len(t, list, 1)

	ok, err = s.Delete(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.False(t, ok, "a second delete is a no-op")
	ok, err = s.Delete(ctx, "nope", "art_nope")
	require.NoError(t, err)
	assert.False(t, ok)
}

// Copy puts the artifact in the destination home under the same ref with its
// bytes and its whole record (mime, description, creator, time) and the
// destination's home; the source stays; a second copy is a no-op that
// returns what is there; another home is untouched.
func testCopy(t *testing.T, s domain.ArtifactStore) {
	data := []byte("a state document")
	a, err := s.Put(ctx, "o", domain.StateMIME, data, "arbor.state", t0)
	require.NoError(t, err)
	require.NoError(t, s.SetDescription(ctx, "o", a.Ref, "described"))
	require.NoError(t, s.Copy(ctx, "o", "f", a.Ref))
	got, err := s.Stat(ctx, "f", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, a.Ref, got.Ref)
	assert.Equal(t, "f", got.SessionID)
	assert.Equal(t, domain.StateMIME, got.Mime)
	assert.Equal(t, "described", got.Description)
	assert.Equal(t, "arbor.state", got.CreatedBy)
	assert.Equal(t, t0, got.CreatedAt)
	assert.EqualValues(t, len(data), got.Bytes)
	art, b, err := s.Get(ctx, "f", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, data, b)
	assert.Equal(t, got, art)
	_, b, err = s.Get(ctx, "o", a.Ref)
	require.NoError(t, err, "the source stays")
	assert.Equal(t, data, b)

	// the copy is its own: the origin's delete takes nothing from it
	ok, err := s.Delete(ctx, "o", a.Ref)
	require.NoError(t, err)
	require.True(t, ok)
	_, b, err = s.Get(ctx, "f", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, data, b, "the copy outlives its source")

	// idempotent: a second copy leaves the destination the source's copy
	_, err = s.Put(ctx, "o", domain.StateMIME, data, "arbor.state", t0)
	require.NoError(t, err)
	require.NoError(t, s.Copy(ctx, "o", "f", a.Ref))
	again, err := s.Stat(ctx, "f", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, a.Ref, again.Ref)
	assert.Equal(t, "f", again.SessionID)
	list, err := s.List(ctx, "f")
	require.NoError(t, err)
	assert.Len(t, list, 1)
	list, err = s.List(ctx, "elsewhere")
	require.NoError(t, err)
	assert.Empty(t, list)
}

// A source that holds none is not_found and writes nothing at the
// destination, and a copy needs both homes.
func testCopyMissing(t *testing.T, s domain.ArtifactStore) {
	err := s.Copy(ctx, "o", "f", "art_nope")
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)
	a, err := s.Put(ctx, "other", "text/plain", []byte("elsewhere"), "x", t0)
	require.NoError(t, err)
	err = s.Copy(ctx, "o", "f", a.Ref)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "a ref of another home is not the source's: %v", err)
	list, err := s.List(ctx, "f")
	require.NoError(t, err)
	assert.Empty(t, list, "nothing written")
	err = s.Copy(ctx, "", "f", a.Ref)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	err = s.Copy(ctx, "o", "", a.Ref)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// A done context is refused as unavailable (retryable), and writes nothing.
func testCopyDoneContext(t *testing.T, s domain.ArtifactStore) {
	a, err := s.Put(ctx, "o", "text/plain", []byte("kept"), "x", t0)
	require.NoError(t, err)
	done, cancel := context.WithCancel(ctx)
	cancel()
	err = s.Copy(done, "o", "f", a.Ref)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.As(err).Retryable)
	list, err := s.List(ctx, "f")
	require.NoError(t, err)
	assert.Empty(t, list)
	assert.NoError(t, s.Copy(ctx, "o", "f", a.Ref), "and succeeds with a live one")
}

// PutNamed stores what it is given under the ref it is given, with the
// record it is given; a ref the home holds is returned as it is. (A store
// that holds the bytes as they are takes any stated length; one that seals
// them takes the plaintext's, which is the data's: ExtraPutNamed.)
func testPutNamed(t *testing.T, s domain.ArtifactStore) {
	data := []byte("the bytes, named by a ref of the caller's")
	want := domain.Artifact{Ref: domain.ArtifactRef([]byte("the plaintext")), SessionID: "s1", Mime: "text/plain", Bytes: int64(len(data)), CreatedBy: "u1", CreatedAt: t0}
	got, err := s.PutNamed(ctx, want, data)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	st, err := s.Stat(ctx, "s1", want.Ref)
	require.NoError(t, err)
	assert.Equal(t, want, st, "the record is the caller's")
	_, b, err := s.Get(ctx, "s1", want.Ref)
	require.NoError(t, err)
	assert.Equal(t, data, b)

	again := want
	again.CreatedBy = "u2"
	got, err = s.PutNamed(ctx, again, []byte("THE BYTES, NAMED BY A REF OF THE CALLER'S"))
	require.NoError(t, err)
	assert.Equal(t, want, got, "a ref the home holds is returned unchanged")
	_, b, err = s.Get(ctx, "s1", want.Ref)
	require.NoError(t, err)
	assert.Equal(t, data, b)

	zero := domain.Artifact{Ref: "art_zero", SessionID: "s1", Mime: "text/plain", CreatedAt: t0}
	got, err = s.PutNamed(ctx, zero, []byte("12345"))
	require.NoError(t, err)
	assert.EqualValues(t, 5, got.Bytes, "no stated length is the data's")

	for name, bad := range map[string]domain.Artifact{
		"no ref":     {SessionID: "s1", Mime: "text/plain"},
		"ref format": {Ref: "sha_x", SessionID: "s1", Mime: "text/plain"},
		"no home":    {Ref: "art_x", Mime: "text/plain"},
		"no mime":    {Ref: "art_x", SessionID: "s1"},
		"bad length": {Ref: "art_x", SessionID: "s1", Mime: "text/plain", Bytes: -1},
	} {
		_, err = s.PutNamed(ctx, bad, []byte("x"))
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%s: %v", name, err)
	}
	_, err = s.PutNamed(ctx, want, nil)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "no data")
}

// GetRange reads the bytes of a range and says the whole length: a range
// inside, across the end, at the end and past it, an empty one, and the
// refusals.
func testGetRange(t *testing.T, s domain.ArtifactStore) {
	data := []byte("0123456789abcdef")
	a, err := s.Put(ctx, "s1", "text/plain", data, "u", t0)
	require.NoError(t, err)
	for _, c := range []struct {
		off, n int64
		want   string
	}{
		{0, 4, "0123"},
		{10, 3, "abc"},
		{12, 100, "cdef"},
		{0, 100, string(data)},
		{16, 4, ""},
		{99, 4, ""},
		{3, 0, ""},
	} {
		r, err := s.GetRange(ctx, "s1", a.Ref, c.off, c.n)
		require.NoError(t, err, "off %d n %d", c.off, c.n)
		assert.Equal(t, c.want, string(r.Data), "off %d n %d", c.off, c.n)
		assert.EqualValues(t, len(data), r.Total)
		assert.Equal(t, a, r.Artifact)
	}
	_, err = s.GetRange(ctx, "s1", a.Ref, -1, 4)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	_, err = s.GetRange(ctx, "s1", a.Ref, 0, -4)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	_, err = s.GetRange(ctx, "s1", "art_nope", 0, 4)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)
	_, err = s.GetRange(ctx, "s2", a.Ref, 0, 4)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "another home: %v", err)
}

// Offer marks one blob of a home as offered to the session's participants
// (Artifact.Offered): the flag is on the record Stat, Get, GetRange and List
// return, nothing else of the record changes (the bytes, the description,
// the creator, the time), another blob of the home and the same bytes in
// another home are untouched, and offering again is a no-op.
func testOffer(t *testing.T, s domain.ArtifactStore) {
	data := []byte("a report the agent made")
	a, err := s.Put(ctx, "s1", "text/csv", data, "agent-1", t0)
	require.NoError(t, err)
	assert.False(t, a.Offered, "a blob is not offered when it is put")
	other, err := s.Put(ctx, "s1", "text/plain", []byte("another"), "agent-1", t0)
	require.NoError(t, err)
	elsewhere, err := s.Put(ctx, "s2", "text/csv", data, "agent-1", t0)
	require.NoError(t, err)
	require.NoError(t, s.SetDescription(ctx, "s1", a.Ref, "described"))

	require.NoError(t, s.Offer(ctx, "s1", a.Ref))
	want := a
	want.Offered, want.Description = true, "described"
	got, err := s.Stat(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, want, got, "the record is the same but for the flag")
	art, b, err := s.Get(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, want, art)
	assert.Equal(t, data, b, "the bytes are untouched")
	r, err := s.GetRange(ctx, "s1", a.Ref, 0, 100)
	require.NoError(t, err)
	assert.True(t, r.Artifact.Offered, "a ranged read says it too")
	list, err := s.List(ctx, "s1")
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, l := range list {
		assert.Equal(t, l.Ref == a.Ref, l.Offered, "%s: only the offered one is", l.Ref)
	}
	got, err = s.Stat(ctx, "s1", other.Ref)
	require.NoError(t, err)
	assert.False(t, got.Offered, "another blob of the home is not offered")
	got, err = s.Stat(ctx, "s2", elsewhere.Ref)
	require.NoError(t, err)
	assert.False(t, got.Offered, "the same bytes in another home are not offered")

	require.NoError(t, s.Offer(ctx, "s1", a.Ref), "an offer repeated is a no-op")
	got, err = s.Stat(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	// a description set after the offer keeps it, and a put of the same
	// bytes again returns the record as it is (offered), not a new one
	require.NoError(t, s.SetDescription(ctx, "s1", a.Ref, "later"))
	got, err = s.Stat(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.True(t, got.Offered, "a description does not take the offer back")
	again, err := s.Put(ctx, "s1", "text/csv", data, "agent-2", t0.Add(time.Second))
	require.NoError(t, err)
	assert.True(t, again.Offered, "the same bytes put again are the blob that was offered")
	assert.Equal(t, "agent-1", again.CreatedBy)
}

// An offer of a blob the home does not hold is not_found.artifact and writes
// nothing (no record appears for it), a home and a ref are required, and a
// done context is refused as unavailable.
func testOfferRefusals(t *testing.T, s domain.ArtifactStore) {
	a, err := s.Put(ctx, "s1", "text/plain", []byte("mine"), "x", t0)
	require.NoError(t, err)
	err = s.Offer(ctx, "s1", "art_nope")
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)
	err = s.Offer(ctx, "s2", a.Ref)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "another home's blob is not this home's: %v", err)
	list, err := s.List(ctx, "s2")
	require.NoError(t, err)
	assert.Empty(t, list, "a refused offer made no record")
	err = s.Offer(ctx, "", a.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "no home: %v", err)
	err = s.Offer(ctx, "s1", "")
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "no ref: %v", err)
	done, cancel := context.WithCancel(ctx)
	cancel()
	err = s.Offer(done, "s1", a.Ref)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "a done context is unavailable: %v", err)
	got, err := s.Stat(ctx, "s1", a.Ref)
	require.NoError(t, err)
	assert.False(t, got.Offered, "a refused offer offered nothing")
}

// A copy (a fork's) carries the flag: what the session's participants could
// read in the origin they read in the fork, the destination's record the
// source's, offered or not.
func testCopyCarriesTheOffer(t *testing.T, s domain.ArtifactStore) {
	offered, err := s.Put(ctx, "o", "text/csv", []byte("offered"), "agent-1", t0)
	require.NoError(t, err)
	plain, err := s.Put(ctx, "o", "text/csv", []byte("not offered"), "agent-1", t0)
	require.NoError(t, err)
	require.NoError(t, s.Offer(ctx, "o", offered.Ref))
	require.NoError(t, s.Copy(ctx, "o", "f", offered.Ref))
	require.NoError(t, s.Copy(ctx, "o", "f", plain.Ref))
	got, err := s.Stat(ctx, "f", offered.Ref)
	require.NoError(t, err)
	assert.True(t, got.Offered, "the copy of an offered blob is offered")
	got, err = s.Stat(ctx, "f", plain.Ref)
	require.NoError(t, err)
	assert.False(t, got.Offered, "the copy of one that was not is not")
	// the copy's offer is its own: taking nothing from the origin
	ok, err := s.Delete(ctx, "o", offered.Ref)
	require.NoError(t, err)
	require.True(t, ok)
	got, err = s.Stat(ctx, "f", offered.Ref)
	require.NoError(t, err)
	assert.True(t, got.Offered, "the copy outlives its source, offered")
}

// ExtraPutNamed is what a store that holds its bytes as they are adds to
// the contract: the length a caller states is recorded as stated (a
// sealing decorator's blob is longer than the plaintext it stands for).
func ExtraPutNamed(t *testing.T, s domain.ArtifactStore) {
	data := []byte("sealed bytes, longer than the plaintext they stand for")
	want := domain.Artifact{Ref: domain.ArtifactRef([]byte("the plaintext")), SessionID: "s1", Mime: "text/plain", Bytes: 13, CreatedBy: "u1", CreatedAt: t0}
	got, err := s.PutNamed(ctx, want, data)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	st, err := s.Stat(ctx, "s1", want.Ref)
	require.NoError(t, err)
	assert.EqualValues(t, 13, st.Bytes, "the length stated, not the data's")
	r, err := s.GetRange(ctx, "s1", want.Ref, 0, 1000)
	require.NoError(t, err)
	assert.EqualValues(t, len(data), r.Total, "the range's total is the store's own")
}

// RunRewriter executes the contract of domain.ArtifactRewriter against the
// stores f builds, which must implement it (a store that does not fails the
// run: a recrypt cannot re-seal a blob in a store that cannot replace one).
func RunRewriter(t *testing.T, f Factory) {
	t.Helper()
	t.Run("RewriteKeepsTheRecord", func(t *testing.T) {
		s, ok := f(t).(domain.ArtifactRewriter)
		require.True(t, ok, "the store implements domain.ArtifactRewriter")
		store := s.(domain.ArtifactStore)
		a, err := store.Put(ctx, "s1", "text/plain", []byte("first bytes"), "agent-1", t0)
		require.NoError(t, err)
		require.NoError(t, store.SetDescription(ctx, "s1", a.Ref, "a description"))
		require.NoError(t, s.Rewrite(ctx, "s1", a.Ref, []byte("second, longer bytes")))

		_, data, err := store.Get(ctx, "s1", a.Ref)
		require.NoError(t, err)
		assert.Equal(t, "second, longer bytes", string(data), "a read sees the new bytes")
		got, err := store.Stat(ctx, "s1", a.Ref)
		require.NoError(t, err)
		assert.Equal(t, a.Ref, got.Ref, "the ref is kept")
		assert.Equal(t, "text/plain", got.Mime)
		assert.Equal(t, "agent-1", got.CreatedBy)
		assert.Equal(t, "a description", got.Description)
		assert.Equal(t, a.Bytes, got.Bytes, "the record's Bytes is the plaintext's, kept")
		recs, err := store.List(ctx, "s1")
		require.NoError(t, err)
		assert.Len(t, recs, 1)
	})
	t.Run("RewriteOfWhatIsNotThere", func(t *testing.T) {
		s, ok := f(t).(domain.ArtifactRewriter)
		require.True(t, ok)
		store := s.(domain.ArtifactStore)
		a, err := store.Put(ctx, "s1", "text/plain", []byte("x"), "agent-1", t0)
		require.NoError(t, err)
		assert.True(t, domain.HasCode(s.Rewrite(ctx, "s1", "art_missing", []byte("y")), "not_found"))
		assert.True(t, domain.HasCode(s.Rewrite(ctx, "s2", a.Ref, []byte("y")), "not_found"), "another home's blob is not this home's")
		_, data, err := store.Get(ctx, "s1", a.Ref)
		require.NoError(t, err)
		assert.Equal(t, "x", string(data), "a refused rewrite changes nothing")
	})
}
