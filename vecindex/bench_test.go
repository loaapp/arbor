package vecindex_test

import (
	"fmt"
	"testing"

	"github.com/loaapp/arbor/vecindex"
)

// splitmix is a tiny seeded generator of the benchmark's vectors: the same
// numbers on every machine, and a million of them cheap.
type splitmix uint64

func (s *splitmix) next() uint64 {
	*s += 0x9e3779b97f4a7c15
	z := uint64(*s)
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (s *splitmix) vec(dim int) []float32 {
	v := make([]float32, dim)
	for i := range v {
		v[i] = float32(int64(s.next()>>40)-(1<<23)) / (1 << 23)
	}
	return v
}

// BenchmarkScan is the exact scan at the sizes of
// docs/2026-12-26-design-embeddings.md §5.2: one query over a matrix of n
// chunks of 768 components (nomic-embed-text's, the dev model), top 10, with no
// filter, and with a filter that admits one row in ten. The matrix is built
// once, smallest size first; the time is the scan alone.
//
//	go test ./vecindex -run '^$' -bench Scan -benchtime 10x
func BenchmarkScan(b *testing.B) {
	const dim = 768
	rng := splitmix(42)
	m, _ := vecindex.NewMatrix(dim)
	q := rng.vec(dim)
	built := 0
	for _, n := range []int{1_000, 10_000, 100_000, 1_000_000} {
		m.Grow(n - built)
		for ; built < n; built++ {
			if err := m.Set(fmt.Sprintf("chunk-%07d", built), rng.vec(dim)); err != nil {
				b.Fatal(err)
			}
		}
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			b.SetBytes(int64(m.Size()))
			for i := 0; i < b.N; i++ {
				if _, err := m.Search(q, 10, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("n=%d/filter=10pct", n), func(b *testing.B) {
			allow := func(id string) bool { return id[len(id)-1] == '7' }
			for i := 0; i < b.N; i++ {
				if _, err := m.Search(q, 10, allow); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkScanWide is the same scan at 1024 components (mxbai-embed-large's)
// over 100,000 chunks.
func BenchmarkScanWide(b *testing.B) {
	const dim, n = 1024, 100_000
	rng := splitmix(43)
	m, _ := vecindex.NewMatrix(dim)
	m.Grow(n)
	for i := 0; i < n; i++ {
		_ = m.Set(fmt.Sprintf("chunk-%07d", i), rng.vec(dim))
	}
	q := rng.vec(dim)
	b.SetBytes(int64(m.Size()))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = m.Search(q, 10, nil)
	}
}

// BenchmarkDecode is what a cold scope pays before its first scan: the
// blobs of n chunks decoded and set into a matrix, per chunk.
func BenchmarkDecodeAndSet(b *testing.B) {
	const dim = 768
	rng := splitmix(44)
	blob, _ := vecindex.Encode(rng.vec(dim))
	m, _ := vecindex.NewMatrix(dim)
	b.SetBytes(int64(len(blob)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v, err := vecindex.Decode(blob, dim)
		if err != nil {
			b.Fatal(err)
		}
		_ = m.Set(fmt.Sprint(i%1000), v)
	}
}
