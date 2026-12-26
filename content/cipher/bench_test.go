package cipher_test

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
)

// The numbers of docs/2026-12-26-design-content-encryption.md §10, measured
// on the built-in cipher over the in-memory key source (a cached key: the
// hot path). Run: go test ./content/cipher -run '^$' -bench . -benchmem

func benchCipher() (*cipher.Cipher, domain.ScopeKey) {
	clock := ciphertest.NewClock(t0())
	return cipher.New(ciphertest.NewFake(clock), clock), domain.PartitionScope("support", "acme")
}

func plain(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i * 31)
	}
	return b
}

var sizes = []struct {
	name string
	n    int
}{{"64B", 64}, {"4KiB", 4 << 10}, {"1MiB", 1 << 20}}

func BenchmarkSeal(b *testing.B) {
	c, scope := benchCipher()
	ctx := context.Background()
	for _, s := range sizes {
		b.Run(s.name, func(b *testing.B) {
			pt := plain(s.n)
			b.SetBytes(int64(s.n))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := c.Seal(ctx, scope, "kernel.body", pt); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkOpen(b *testing.B) {
	c, scope := benchCipher()
	ctx := context.Background()
	for _, s := range sizes {
		b.Run(s.name, func(b *testing.B) {
			sealed, err := c.Seal(ctx, scope, "kernel.body", plain(s.n))
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(s.n))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := c.Open(ctx, scope, "kernel.body", sealed); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkDigest(b *testing.B) {
	c, scope := benchCipher()
	ctx := context.Background()
	for _, s := range sizes {
		b.Run(s.name, func(b *testing.B) {
			pt := plain(s.n)
			b.SetBytes(int64(s.n))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := c.Digest(ctx, scope, pt); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

const blob = 15 << 20

func BenchmarkSealStream15MiB(b *testing.B) {
	c, scope := benchCipher()
	ctx := context.Background()
	pt := plain(blob)
	b.SetBytes(blob)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if err := c.SealStream(ctx, scope, "artifact.blob", "art_1", bytes.NewReader(pt), io.Discard); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOpenStream15MiB(b *testing.B) {
	c, scope := benchCipher()
	ctx := context.Background()
	var sealed bytes.Buffer
	if err := c.SealStream(ctx, scope, "artifact.blob", "art_1", bytes.NewReader(plain(blob)), &sealed); err != nil {
		b.Fatal(err)
	}
	src := bytes.NewReader(sealed.Bytes())
	out := make([]byte, blob)
	b.Run("whole", func(b *testing.B) {
		b.SetBytes(blob)
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			r, err := c.OpenAt(ctx, scope, "artifact.blob", "art_1", src, int64(sealed.Len()))
			if err != nil {
				b.Fatal(err)
			}
			if _, err := r.ReadAt(out, 0); err != nil && err != io.EOF {
				b.Fatal(err)
			}
		}
	})
	b.Run("range4KiB", func(b *testing.B) {
		r, err := c.OpenAt(ctx, scope, "artifact.blob", "art_1", src, int64(sealed.Len()))
		if err != nil {
			b.Fatal(err)
		}
		b.SetBytes(4 << 10)
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := r.ReadAt(out[:4<<10], int64(7<<20+i%1000)); err != nil {
				b.Fatal(err)
			}
		}
	})
}
