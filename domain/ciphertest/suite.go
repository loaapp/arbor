package ciphertest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Harness is what an implementation hands the suite. Source, Cipher or
// both may be set: the groups of what is set run.
type Harness struct {
	// Cipher is the content cipher under test.
	Cipher domain.ContentCipher
	// Source is the key source under test. For a cipher built over a
	// source it is that source, which lets the suite rotate and destroy
	// below the cipher.
	Source domain.KeySource
	// Rotate makes a scope's next key version where the cipher has no
	// Source to ask (Source.Rotate when nil).
	Rotate func(ctx context.Context, scope domain.ScopeKey) error
	// Advance moves the clock the cipher and the source share past a key's
	// life.
	Advance func(d time.Duration)
	// Calls counts the calls the key service has had; nil skips the
	// caching group.
	Calls func() int
	// SetDown makes the key service refuse every call (true) or serve
	// again; nil skips the failure group.
	SetDown func(down bool)
}

// Run holds an implementation to the contract: each group is a test of its
// own that fails alone and says what to fix. open returns a fresh
// harness.
func Run(t *testing.T, open func(t *testing.T) Harness) {
	t.Helper()
	groups := []struct {
		name string
		src  bool
		fn   func(*testing.T, Harness)
	}{
		{"SourceDataKeys", true, sourceDataKeys},
		{"SourceSubkeys", true, sourceSubkeys},
		{"SourceRotation", true, sourceRotation},
		{"SourceDigestKeys", true, sourceDigestKeys},
		{"SourceDestroy", true, sourceDestroy},
		{"SourceFailures", true, sourceFailures},
		{"SealOpenRoundTrip", false, sealOpenRoundTrip},
		{"SealIsRandom", false, sealIsRandom},
		{"SealNamesItsKey", false, sealNamesItsKey},
		{"ClassScopeAndTamperAreBound", false, bindings},
		{"DigestIsKeyed", false, digestIsKeyed},
		{"StreamRoundTripAndRange", false, streamRoundTrip},
		{"StreamRefusesTruncationReorderAndOtherBlobs", false, streamRefusals},
		{"CipherRotation", false, cipherRotation},
		{"CipherDestroy", false, cipherDestroy},
		{"CipherFailures", false, cipherFailures},
		{"KeyCaching", false, keyCaching},
		{"Concurrency", false, concurrency},
	}
	for _, g := range groups {
		t.Run(g.name, func(t *testing.T) {
			h := open(t)
			if g.src && h.Source == nil {
				t.Skip("no key source in the harness")
			}
			if !g.src && h.Cipher == nil {
				t.Skip("no content cipher in the harness")
			}
			g.fn(t, h)
		})
	}
}

var (
	partA = domain.PartitionScope("support", "acme")
	partB = domain.PartitionScope("support", "globex")
	appS  = domain.AppScope("support")
)

func code(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want an error %s, got none", want)
	}
	if !domain.HasCode(err, want) {
		t.Fatalf("want an error %s, got %v", want, err)
	}
}

func noErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func equal(t *testing.T, got, want []byte, what string) {
	t.Helper()
	if !bytes.Equal(got, want) {
		t.Fatalf("%s: got %d bytes, want %d bytes (differ)", what, len(got), len(want))
	}
}

// pattern is deterministic, non-repeating-enough content of n bytes.
func pattern(n int) []byte {
	b := make([]byte, n)
	var x uint32 = 2463534242
	for i := range b {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		b[i] = byte(x)
	}
	return b
}

func rotate(t *testing.T, h Harness, scope domain.ScopeKey) {
	t.Helper()
	ctx := context.Background()
	switch {
	case h.Rotate != nil:
		noErr(t, h.Rotate(ctx, scope))
	case h.Source != nil:
		_, err := h.Source.Rotate(ctx, scope)
		noErr(t, err)
	default:
		t.Skip("the harness has no way to rotate")
	}
	if h.Advance != nil {
		h.Advance(time.Hour) // past any cached key, so the next seal asks again
	}
}

// --- key source ---

func sourceDataKeys(t *testing.T, h Harness) {
	ctx := context.Background()
	k, err := h.Source.DataKey(ctx, partA, 0)
	noErr(t, err)
	if len(k.Key) != 32 {
		t.Fatalf("a data key is 32 bytes (AES-256), got %d", len(k.Key))
	}
	if k.Version != 1 || k.ID != domain.KeyIDOf(partA, 1) {
		t.Fatalf("the first key of a scope is version 1 named <scope>#v1, got %d %q", k.Version, k.ID)
	}
	again, err := h.Source.DataKey(ctx, partA, 0)
	noErr(t, err)
	equal(t, again.Key, k.Key, "the current key twice")
	byVersion, err := h.Source.DataKey(ctx, partA, 1)
	noErr(t, err)
	equal(t, byVersion.Key, k.Key, "version 1 is the current")
	other, err := h.Source.DataKey(ctx, partB, 0)
	noErr(t, err)
	if bytes.Equal(other.Key, k.Key) {
		t.Fatal("two scopes share a key")
	}
	_, err = h.Source.DataKey(ctx, partA, 9)
	code(t, err, domain.CodeCipherKey)
	_, err = h.Source.DataKey(ctx, domain.ScopeKey("nonsense"), 0)
	code(t, err, "req.invalid")
}

func sourceSubkeys(t *testing.T, h Harness) {
	ctx := context.Background()
	dk, err := h.Source.DataKey(ctx, partA, 0)
	noErr(t, err)
	d1, err := h.Source.Subkey(ctx, partA, 0, domain.PurposeStream)
	noErr(t, err)
	d2, err := h.Source.Subkey(ctx, partA, 1, domain.PurposeStream)
	noErr(t, err)
	s1, err := h.Source.Subkey(ctx, partA, 0, "other")
	noErr(t, err)
	o1, err := h.Source.Subkey(ctx, partB, 0, domain.PurposeStream)
	noErr(t, err)
	if len(d1) != 32 {
		t.Fatalf("a subkey is 32 bytes, got %d", len(d1))
	}
	equal(t, d1, d2, "a purpose's subkey is deterministic")
	if bytes.Equal(d1, s1) {
		t.Fatal("two purposes share a subkey")
	}
	if bytes.Equal(d1, o1) {
		t.Fatal("two scopes share a subkey")
	}
	if bytes.Equal(d1, dk.Key) {
		t.Fatal("a subkey is the data key itself")
	}
}

func sourceRotation(t *testing.T, h Harness) {
	ctx := context.Background()
	v1, err := h.Source.DataKey(ctx, partA, 0)
	noErr(t, err)
	digest1, err := h.Source.DigestKey(ctx, partA, 0)
	noErr(t, err)
	v, err := h.Source.Rotate(ctx, partA)
	noErr(t, err)
	if v != 2 {
		t.Fatalf("the rotation of a scope at version 1 makes version 2, got %d", v)
	}
	cur, err := h.Source.DataKey(ctx, partA, 0)
	noErr(t, err)
	if cur.Version != 2 || bytes.Equal(cur.Key, v1.Key) {
		t.Fatalf("the current key after a rotation is a new version 2, got version %d", cur.Version)
	}
	old, err := h.Source.DataKey(ctx, partA, 1)
	noErr(t, err)
	equal(t, old.Key, v1.Key, "version 1 after a rotation")
	digest2, err := h.Source.DigestKey(ctx, partA, 0)
	noErr(t, err)
	if digest2.Generation != digest1.Generation || digest2.ID != digest1.ID {
		t.Fatalf("a rotation of the data key moved the digest key: %s to %s", digest1.ID, digest2.ID)
	}
	equal(t, digest2.Key, digest1.Key, "the digest key across a rotation of the data key")
}

// sourceDigestKeys is D15: a scope's digest key is its own lineage, made on
// first use, 32 random bytes that are not the data key nor derived from it,
// never moved by a rotation of the data key, replaced only on request (the
// next generation, the older still readable for a re-hash) and destroyed
// with its scope.
func sourceDigestKeys(t *testing.T, h Harness) {
	ctx := context.Background()
	k, err := h.Source.DigestKey(ctx, partA, 0)
	noErr(t, err)
	if len(k.Key) != 32 {
		t.Fatalf("a digest key is 32 bytes, got %d", len(k.Key))
	}
	if k.Generation != 1 || k.ID != domain.DigestKeyIDOf(partA, 1) {
		t.Fatalf("the first digest key of a scope is generation 1 named <scope>#d1, got %d %q", k.Generation, k.ID)
	}
	dk, err := h.Source.DataKey(ctx, partA, 0)
	noErr(t, err)
	if bytes.Equal(k.Key, dk.Key) {
		t.Fatal("the digest key is the data key")
	}
	for _, p := range []string{domain.PurposeStream, "digest", "other"} {
		sk, err := h.Source.Subkey(ctx, partA, 0, p)
		noErr(t, err)
		if bytes.Equal(k.Key, sk) {
			t.Fatalf("the digest key is the data key's %q subkey: it must be a lineage of its own", p)
		}
	}
	again, err := h.Source.DigestKey(ctx, partA, 0)
	noErr(t, err)
	equal(t, again.Key, k.Key, "the current digest key twice")
	byGen, err := h.Source.DigestKey(ctx, partA, 1)
	noErr(t, err)
	equal(t, byGen.Key, k.Key, "generation 1 is the current")
	other, err := h.Source.DigestKey(ctx, partB, 0)
	noErr(t, err)
	if bytes.Equal(other.Key, k.Key) {
		t.Fatal("two scopes share a digest key")
	}
	_, err = h.Source.DigestKey(ctx, partA, 9)
	code(t, err, domain.CodeCipherKey)

	// a rotation of the data key, twice, moves nothing
	for range 2 {
		_, err = h.Source.Rotate(ctx, partA)
		noErr(t, err)
	}
	after, err := h.Source.DigestKey(ctx, partA, 0)
	noErr(t, err)
	equal(t, after.Key, k.Key, "the digest key after two rotations of the data key")
	if after.Generation != 1 {
		t.Fatalf("a rotation of the data key made digest generation %d", after.Generation)
	}

	// a replacement is the next generation and the new current; the old
	// one still reads, for the re-hash
	g, err := h.Source.ReplaceDigestKey(ctx, partA)
	noErr(t, err)
	if g != 2 {
		t.Fatalf("the replacement of generation 1 makes generation 2, got %d", g)
	}
	cur, err := h.Source.DigestKey(ctx, partA, 0)
	noErr(t, err)
	if cur.Generation != 2 || bytes.Equal(cur.Key, k.Key) {
		t.Fatalf("the current digest key after a replacement is a new generation 2, got %d", cur.Generation)
	}
	old, err := h.Source.DigestKey(ctx, partA, 1)
	noErr(t, err)
	equal(t, old.Key, k.Key, "generation 1 after a replacement")
	// the data key is untouched by it
	dk2, err := h.Source.DataKey(ctx, partA, 0)
	noErr(t, err)
	if dk2.Version != 3 {
		t.Fatalf("a replacement of the digest key moved the data key to version %d", dk2.Version)
	}

	// erase: the scope's digest keys go with it, a sibling's stay, and a
	// later use makes a key that is not the old one
	sib, err := h.Source.DigestKey(ctx, partB, 0)
	noErr(t, err)
	noErr(t, h.Source.Destroy(ctx, partA))
	_, err = h.Source.DigestKey(ctx, partA, 1)
	code(t, err, domain.CodeCipherKey)
	_, err = h.Source.DigestKey(ctx, partA, 2)
	code(t, err, domain.CodeCipherKey)
	sib2, err := h.Source.DigestKey(ctx, partB, 0)
	noErr(t, err)
	equal(t, sib2.Key, sib.Key, "a sibling scope's digest key after the other's erase")
	fresh, err := h.Source.DigestKey(ctx, partA, 0)
	noErr(t, err)
	if fresh.Generation != 1 || bytes.Equal(fresh.Key, k.Key) || bytes.Equal(fresh.Key, cur.Key) {
		t.Fatalf("an erased scope's next digest key is new, at generation 1 (got generation %d)", fresh.Generation)
	}
	// the app scope's destruction takes its partitions' digest keys
	noErr(t, h.Source.Destroy(ctx, appS))
	_, err = h.Source.DigestKey(ctx, partB, 1)
	code(t, err, domain.CodeCipherKey)
}

func sourceDestroy(t *testing.T, h Harness) {
	ctx := context.Background()
	for _, s := range []domain.ScopeKey{appS, partA, partB, domain.AppScope("billing")} {
		_, err := h.Source.DataKey(ctx, s, 0)
		noErr(t, err)
	}
	noErr(t, h.Source.Destroy(ctx, partA))
	_, err := h.Source.DataKey(ctx, partA, 1)
	code(t, err, domain.CodeCipherKey)
	for _, s := range []domain.ScopeKey{appS, partB, domain.AppScope("billing")} {
		_, err := h.Source.DataKey(ctx, s, 1)
		noErr(t, err)
	}
	noErr(t, h.Source.Destroy(ctx, appS))
	_, err = h.Source.DataKey(ctx, partB, 1)
	code(t, err, domain.CodeCipherKey)
	_, err = h.Source.DataKey(ctx, domain.AppScope("billing"), 1)
	noErr(t, err)
	// a later use makes a new key
	k, err := h.Source.DataKey(ctx, partA, 0)
	noErr(t, err)
	if k.Version != 1 {
		t.Fatalf("a destroyed scope's next key starts again at version 1, got %d", k.Version)
	}
}

func sourceFailures(t *testing.T, h Harness) {
	if h.SetDown == nil {
		t.Skip("no way to take the key service down")
	}
	ctx := context.Background()
	h.SetDown(true)
	_, err := h.Source.DataKey(ctx, partA, 0)
	code(t, err, domain.CodeCipherUnavailable)
	if !domain.IsRetryable(err) {
		t.Fatal("a key service that is down is retryable")
	}
	_, err = h.Source.Subkey(ctx, partA, 0, domain.PurposeStream)
	code(t, err, domain.CodeCipherUnavailable)
	_, err = h.Source.DigestKey(ctx, partA, 0)
	code(t, err, domain.CodeCipherUnavailable)
	_, err = h.Source.ReplaceDigestKey(ctx, partA)
	code(t, err, domain.CodeCipherUnavailable)
	h.SetDown(false)
	_, err = h.Source.DataKey(ctx, partA, 0)
	noErr(t, err)
	done, cancel := context.WithCancel(ctx)
	cancel()
	_, err = h.Source.DataKey(done, partA, 0)
	code(t, err, "unavailable")
	if !domain.IsRetryable(err) {
		t.Fatal("a done context is refused as unavailable, retryable")
	}
}

// --- content cipher ---

func sealOpenRoundTrip(t *testing.T, h Harness) {
	ctx := context.Background()
	cases := map[string][]byte{
		"empty":  {},
		"short":  []byte("hello"),
		"text":   []byte(`{"text":"my password is hunter2"}`),
		"binary": pattern(4096),
		"large":  pattern(3<<20 + 17),
	}
	for _, class := range []string{"kernel.body", "kernel.state", "memory.note", "quality.doc"} {
		for name, pt := range cases {
			sealed, err := h.Cipher.Seal(ctx, partA, class, pt)
			noErr(t, err)
			if !domain.IsSealed(sealed) {
				t.Fatalf("%s/%s: a sealed value is enc1.<alg>.<keyid>.<data>, got %.40q", class, name, sealed)
			}
			if len(pt) >= 5 && strings.Contains(sealed, string(pt[:5])) && name == "short" {
				t.Fatalf("%s/%s: the plaintext is in the sealed text", class, name)
			}
			got, err := h.Cipher.Open(ctx, partA, class, sealed)
			noErr(t, err)
			equal(t, got, pt, class+"/"+name)
		}
	}
}

func sealIsRandom(t *testing.T, h Harness) {
	ctx := context.Background()
	a, err := h.Cipher.Seal(ctx, partA, "kernel.body", []byte("yes"))
	noErr(t, err)
	b, err := h.Cipher.Seal(ctx, partA, "kernel.body", []byte("yes"))
	noErr(t, err)
	if a == b {
		t.Fatal("the same plaintext sealed twice is the same text: the nonce must be random")
	}
}

func sealNamesItsKey(t *testing.T, h Harness) {
	ctx := context.Background()
	sealed, err := h.Cipher.Seal(ctx, partA, "kernel.body", []byte("x"))
	noErr(t, err)
	p, err := domain.ParseSealed(sealed)
	noErr(t, err)
	if p.Scope != partA || p.Version != 1 {
		t.Fatalf("the sealed value names its scope and key version, got %s v%d", p.Scope, p.Version)
	}
	if p.Alg == "" {
		t.Fatal("the sealed value names its algorithm")
	}
}

func bindings(t *testing.T, h Harness) {
	ctx := context.Background()
	pt := []byte("a secret about acme")
	sealed, err := h.Cipher.Seal(ctx, partA, "kernel.body", pt)
	noErr(t, err)

	_, err = h.Cipher.Open(ctx, partA, "memory.note", sealed)
	code(t, err, domain.CodeContentOpen)

	_, err = h.Cipher.Open(ctx, partB, "kernel.body", sealed)
	code(t, err, domain.CodeContentScope)

	p, err := domain.ParseSealed(sealed)
	noErr(t, err)
	// a value pasted under another tenant's key id does not open as theirs
	forged := p
	forged.Scope, forged.KeyID = partB, domain.KeyIDOf(partB, p.Version)
	if _, err := h.Cipher.Open(ctx, partB, "kernel.body", forged.String()); err == nil {
		t.Fatal("a value sealed under one scope opened under another's key")
	}

	for _, at := range []int{0, len(p.Data) / 2, len(p.Data) - 1} {
		bad := p
		bad.Data = append([]byte(nil), p.Data...)
		bad.Data[at] ^= 0x01
		_, err := h.Cipher.Open(ctx, partA, "kernel.body", bad.String())
		code(t, err, domain.CodeContentOpen)
		if domain.IsRetryable(err) {
			t.Fatal("a value that does not open is not retryable")
		}
	}
	short := p
	short.Data = p.Data[:3]
	_, err = h.Cipher.Open(ctx, partA, "kernel.body", short.String())
	if err == nil {
		t.Fatal("a value cut short opened")
	}

	_, err = h.Cipher.Open(ctx, partA, "kernel.body", "plain text, not sealed")
	code(t, err, domain.CodeContentUnsealed)
	_, err = h.Cipher.Open(ctx, partA, "kernel.body", "enc1.g.garbage")
	code(t, err, domain.CodeContentFormat)
}

func digestIsKeyed(t *testing.T, h Harness) {
	ctx := context.Background()
	data := []byte("the same document")
	d1, err := h.Cipher.Digest(ctx, partA, data)
	noErr(t, err)
	d2, err := h.Cipher.Digest(ctx, partA, data)
	noErr(t, err)
	if d1 != d2 {
		t.Fatal("a digest is stable per scope")
	}
	if len(d1) != 64 {
		t.Fatalf("a digest is 64 hex characters (the shape of a SHA-256), got %d", len(d1))
	}
	if _, err := hex.DecodeString(d1); err != nil {
		t.Fatalf("a digest is hex: %v", err)
	}
	other, err := h.Cipher.Digest(ctx, partB, data)
	noErr(t, err)
	if other == d1 {
		t.Fatal("two scopes have one digest for one plaintext")
	}
	plain := sha256.Sum256(data)
	if d1 == hex.EncodeToString(plain[:]) {
		t.Fatal("a keyed digest is not the plain hash of the plaintext")
	}
	changed, err := h.Cipher.Digest(ctx, partA, []byte("the same document."))
	noErr(t, err)
	if changed == d1 {
		t.Fatal("two plaintexts have one digest")
	}
	if h.Source != nil || h.Rotate != nil {
		rotate(t, h, partA)
		after, err := h.Cipher.Digest(ctx, partA, data)
		noErr(t, err)
		if after != d1 {
			t.Fatal("a rotation changed a digest: refs and blob names would move")
		}
	}
}

// openStream seals pt and opens the result for range reads.
func sealStream(t *testing.T, h Harness, scope domain.ScopeKey, class, ref string, pt []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	noErr(t, h.Cipher.SealStream(context.Background(), scope, class, ref, bytes.NewReader(pt), &buf))
	return buf.Bytes()
}

func openStream(h Harness, scope domain.ScopeKey, class, ref string, sealed []byte) (domain.ContentReader, error) {
	return h.Cipher.OpenAt(context.Background(), scope, class, ref, bytes.NewReader(sealed), int64(len(sealed)))
}

func readAll(t *testing.T, r domain.ContentReader) []byte {
	t.Helper()
	out := make([]byte, r.Size())
	n, err := r.ReadAt(out, 0)
	if err != nil && !(err == io.EOF && n == len(out)) {
		t.Fatalf("read of the whole stream: %d of %d bytes: %v", n, len(out), err)
	}
	return out[:n]
}

func streamRoundTrip(t *testing.T, h Harness) {
	for _, n := range []int{0, 1, 1000, 1<<20 - 1, 1 << 20, 1<<20 + 1, 2 << 20, 2<<20 + 12345, 5<<20 + 7} {
		pt := pattern(n)
		sealed := sealStream(t, h, partA, "artifact.blob", "art_1", pt)
		if n >= 16 && bytes.Contains(sealed, pt[:16]) {
			t.Fatalf("%d bytes: the plaintext is in the sealed stream", n)
		}
		r, err := openStream(h, partA, "artifact.blob", "art_1", sealed)
		noErr(t, err)
		if r.Size() != int64(n) {
			t.Fatalf("%d bytes: Size is %d", n, r.Size())
		}
		equal(t, readAll(t, r), pt, "the whole stream")
		if n < 1<<20 {
			continue
		}
		// ranges: inside a segment, across a boundary, at the end
		for _, rg := range [][2]int{{10, 100}, {1<<20 - 50, 100}, {n - 30, 30}, {1 << 20, 1}, {n / 2, n / 4}} {
			off, ln := rg[0], rg[1]
			if off+ln > n {
				continue
			}
			got := make([]byte, ln)
			m, err := r.ReadAt(got, int64(off))
			if err != nil && !(err == io.EOF && m == ln) {
				t.Fatalf("%d bytes: range %d+%d: %v", n, off, ln, err)
			}
			equal(t, got, pt[off:off+ln], "a range")
		}
		// a read past the end is a short read with io.EOF, as io.ReaderAt says
		got := make([]byte, 100)
		m, err := r.ReadAt(got, int64(n-10))
		if m != 10 || err != io.EOF {
			t.Fatalf("%d bytes: a read past the end returned %d, %v: want 10, io.EOF", n, m, err)
		}
	}
}

func streamRefusals(t *testing.T, h Harness) {
	const seg = 1 << 20
	pt := pattern(3*seg + 500) // four segments
	sealed := sealStream(t, h, partA, "artifact.blob", "art_1", pt)

	// the layout is a header, then four segments of 1 MiB (the last
	// shorter), each with a 16-byte tag: the header is what is left
	overhead := len(sealed) - len(pt)
	if overhead <= 0 {
		t.Fatal("a sealed stream is longer than its plaintext")
	}

	open := func(what string, b []byte, scope domain.ScopeKey, class, ref string) {
		t.Helper()
		r, err := h.Cipher.OpenAt(context.Background(), scope, class, ref, bytes.NewReader(b), int64(len(b)))
		if err == nil {
			buf := make([]byte, r.Size())
			_, err = r.ReadAt(buf, 0)
			if err == io.EOF {
				err = nil
			}
		}
		if err == nil {
			t.Fatalf("%s: a stream that must be refused was read", what)
		}
		if domain.IsRetryable(err) {
			t.Fatalf("%s: a refused stream is not retryable: %v", what, err)
		}
	}

	open("another ref", sealed, partA, "artifact.blob", "art_2")
	open("another class", sealed, partA, "other.class", "art_1")
	open("another scope", sealed, partB, "artifact.blob", "art_1")
	open("truncated by a byte", sealed[:len(sealed)-1], partA, "artifact.blob", "art_1")
	open("truncated by its tail", sealed[:len(sealed)-600], partA, "artifact.blob", "art_1")
	open("an empty tail", sealed[:len(sealed)/2], partA, "artifact.blob", "art_1")
	open("header only", sealed[:overhead/4], partA, "artifact.blob", "art_1")

	bad := append([]byte(nil), sealed...)
	bad[len(bad)/2] ^= 1
	open("a flipped byte", bad, partA, "artifact.blob", "art_1")
	bad = append([]byte(nil), sealed...)
	bad[len(bad)-1] ^= 1
	open("a flipped byte in the last segment", bad, partA, "artifact.blob", "art_1")

	// appended bytes (a stream extended by an attacker)
	open("extended", append(append([]byte(nil), sealed...), pattern(300)...), partA, "artifact.blob", "art_1")

	// a segment of another blob of the same ref moved in: two blobs under
	// one ref and class have different salts, so a segment of one is not
	// the other's
	other := sealStream(t, h, partA, "artifact.blob", "art_1", pt)
	hdr := overhead - 4*16
	full := seg + 16
	mixed := append([]byte(nil), sealed...)
	copy(mixed[hdr+full:hdr+2*full], other[hdr+full:hdr+2*full])
	open("a segment of another blob", mixed, partA, "artifact.blob", "art_1")

	// reordered segments of one blob
	swapped := append([]byte(nil), sealed...)
	copy(swapped[hdr:hdr+full], sealed[hdr+full:hdr+2*full])
	copy(swapped[hdr+full:hdr+2*full], sealed[hdr:hdr+full])
	open("reordered segments", swapped, partA, "artifact.blob", "art_1")

	// the second segment dropped from the middle
	dropped := append(append([]byte(nil), sealed[:hdr+full]...), sealed[hdr+2*full:]...)
	open("a middle segment dropped", dropped, partA, "artifact.blob", "art_1")

	// the stream is still readable untouched
	r, err := openStream(h, partA, "artifact.blob", "art_1", sealed)
	noErr(t, err)
	equal(t, readAll(t, r), pt, "the untouched stream")
}

func cipherRotation(t *testing.T, h Harness) {
	if h.Source == nil && h.Rotate == nil {
		t.Skip("no way to rotate")
	}
	ctx := context.Background()
	before, err := h.Cipher.Seal(ctx, partA, "kernel.body", []byte("before"))
	noErr(t, err)
	streamBefore := sealStream(t, h, partA, "artifact.blob", "r", pattern(1<<20+5))
	rotate(t, h, partA)
	got, err := h.Cipher.Open(ctx, partA, "kernel.body", before)
	noErr(t, err)
	equal(t, got, []byte("before"), "a value sealed before the rotation")
	r, err := openStream(h, partA, "artifact.blob", "r", streamBefore)
	noErr(t, err)
	equal(t, readAll(t, r), pattern(1<<20+5), "a stream sealed before the rotation")
	after, err := h.Cipher.Seal(ctx, partA, "kernel.body", []byte("after"))
	noErr(t, err)
	p, err := domain.ParseSealed(after)
	noErr(t, err)
	if p.Version != 2 {
		t.Fatalf("a seal after a rotation uses the new version 2, got %d", p.Version)
	}
	got, err = h.Cipher.Open(ctx, partA, "kernel.body", after)
	noErr(t, err)
	equal(t, got, []byte("after"), "a value sealed after")
}

func cipherDestroy(t *testing.T, h Harness) {
	ctx := context.Background()
	sealedA, err := h.Cipher.Seal(ctx, partA, "kernel.body", []byte("a"))
	noErr(t, err)
	sealedB, err := h.Cipher.Seal(ctx, partB, "kernel.body", []byte("b"))
	noErr(t, err)
	sealedApp, err := h.Cipher.Seal(ctx, appS, "kernel.body", []byte("app"))
	noErr(t, err)
	stream := sealStream(t, h, partA, "artifact.blob", "d", []byte("a blob"))
	digestA, err := h.Cipher.Digest(ctx, partA, []byte("a document"))
	noErr(t, err)
	digestB, err := h.Cipher.Digest(ctx, partB, []byte("a document"))
	noErr(t, err)

	noErr(t, h.Cipher.Destroy(ctx, partA))
	// the digest key goes with the scope: the same plaintext now has a
	// different digest, and a sibling's is where it was
	afterA, err := h.Cipher.Digest(ctx, partA, []byte("a document"))
	noErr(t, err)
	if afterA == digestA {
		t.Fatal("a destroyed scope's digest key survived: a digest is the same after its erase")
	}
	afterB, err := h.Cipher.Digest(ctx, partB, []byte("a document"))
	noErr(t, err)
	if afterB != digestB {
		t.Fatal("erasing one scope moved a sibling's digest")
	}
	_, err = h.Cipher.Open(ctx, partA, "kernel.body", sealedA)
	code(t, err, domain.CodeCipherKey)
	_, err = openStream(h, partA, "artifact.blob", "d", stream)
	code(t, err, domain.CodeCipherKey)
	for _, c := range []struct {
		s      domain.ScopeKey
		sealed string
		want   string
	}{{partB, sealedB, "b"}, {appS, sealedApp, "app"}} {
		got, err := h.Cipher.Open(ctx, c.s, "kernel.body", c.sealed)
		noErr(t, err)
		equal(t, got, []byte(c.want), "a sibling or parent of a destroyed scope")
	}

	// a later seal makes a new key; the old value stays unreadable
	fresh, err := h.Cipher.Seal(ctx, partA, "kernel.body", []byte("new"))
	noErr(t, err)
	got, err := h.Cipher.Open(ctx, partA, "kernel.body", fresh)
	noErr(t, err)
	equal(t, got, []byte("new"), "a value sealed after the destroy")
	if _, err := h.Cipher.Open(ctx, partA, "kernel.body", sealedA); err == nil {
		t.Fatal("a value opened after its scope's key was destroyed and made again")
	}

	// destroying the app destroys what is below it
	noErr(t, h.Cipher.Destroy(ctx, appS))
	_, err = h.Cipher.Open(ctx, partB, "kernel.body", sealedB)
	code(t, err, domain.CodeCipherKey)
}

func cipherFailures(t *testing.T, h Harness) {
	if h.SetDown == nil {
		t.Skip("no way to take the key service down")
	}
	ctx := context.Background()
	sealed, err := h.Cipher.Seal(ctx, partA, "kernel.body", []byte("x"))
	noErr(t, err)
	if h.Advance != nil {
		h.Advance(time.Hour) // nothing is cached any more
	}
	h.SetDown(true)
	_, err = h.Cipher.Seal(ctx, partB, "kernel.body", []byte("x"))
	code(t, err, domain.CodeCipherUnavailable)
	if !domain.IsRetryable(err) {
		t.Fatal("a seal while the key service is down is retryable, never internal")
	}
	_, err = h.Cipher.Open(ctx, partA, "kernel.body", sealed)
	code(t, err, domain.CodeCipherUnavailable)
	_, err = h.Cipher.Digest(ctx, partB, []byte("x"))
	code(t, err, domain.CodeCipherUnavailable)
	var sink bytes.Buffer
	err = h.Cipher.SealStream(ctx, partB, "artifact.blob", "r", strings.NewReader("x"), &sink)
	code(t, err, domain.CodeCipherUnavailable)
	h.SetDown(false)
	got, err := h.Cipher.Open(ctx, partA, "kernel.body", sealed)
	noErr(t, err)
	equal(t, got, []byte("x"), "after the key service came back")

	done, cancel := context.WithCancel(ctx)
	cancel()
	_, err = h.Cipher.Seal(done, partA, "kernel.body", []byte("x"))
	code(t, err, "unavailable")
	_, err = h.Cipher.Open(done, partA, "kernel.body", sealed)
	code(t, err, "unavailable")
	_, err = h.Cipher.Digest(done, partA, []byte("x"))
	code(t, err, "unavailable")
}

func keyCaching(t *testing.T, h Harness) {
	if h.Calls == nil {
		t.Skip("the key service's calls are not counted")
	}
	ctx := context.Background()
	sealed, err := h.Cipher.Seal(ctx, partA, "kernel.body", []byte("warm"))
	noErr(t, err)
	_, err = h.Cipher.Digest(ctx, partA, []byte("warm"))
	noErr(t, err)
	base := h.Calls()
	const n = 200
	for i := 0; i < n; i++ {
		s, err := h.Cipher.Seal(ctx, partA, "kernel.body", []byte("x"))
		noErr(t, err)
		_, err = h.Cipher.Open(ctx, partA, "kernel.body", s)
		noErr(t, err)
		_, err = h.Cipher.Open(ctx, partA, "kernel.body", sealed)
		noErr(t, err)
		_, err = h.Cipher.Digest(ctx, partA, []byte("x"))
		noErr(t, err)
	}
	if extra := h.Calls() - base; extra > 4 {
		t.Fatalf("%d seals, %d opens and %d digests made %d key service calls: cache the key until its Expires (a KMS call per seal is a millisecond on the hot path)", n, 2*n, n, extra)
	}
}

func concurrency(t *testing.T, h Harness) {
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			scope := partA
			if g%2 == 1 {
				scope = partB
			}
			for i := 0; i < 50; i++ {
				pt := pattern(64 + i)
				s, err := h.Cipher.Seal(ctx, scope, "kernel.body", pt)
				if err != nil {
					errs <- err
					return
				}
				got, err := h.Cipher.Open(ctx, scope, "kernel.body", s)
				if err != nil || !bytes.Equal(got, pt) {
					errs <- err
					if err == nil {
						errs <- domain.Internal("a value opened to other bytes", nil)
					}
					return
				}
				if g == 0 && i%10 == 0 && h.Advance != nil {
					h.Advance(2 * time.Minute) // a key expires while the others are in a call
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent use: %v", err)
	}
}
