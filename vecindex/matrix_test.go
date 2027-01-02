package vecindex_test

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"testing"

	"github.com/loaapp/arbor/vecindex"
)

func randVec(r *rand.Rand, dim int) []float32 {
	v := make([]float32, dim)
	for i := range v {
		v[i] = float32(r.NormFloat64())
	}
	return v
}

// brute is the reference: cosine in float64, every row, sorted.
func brute(rows map[string][]float32, q []float32, allow func(string) bool) []string {
	type sc struct {
		id string
		s  float64
	}
	var all []sc
	for id, v := range rows {
		if allow != nil && !allow(id) {
			continue
		}
		var d, nv, nq float64
		for i := range v {
			d += float64(v[i]) * float64(q[i])
			nv += float64(v[i]) * float64(v[i])
			nq += float64(q[i]) * float64(q[i])
		}
		all = append(all, sc{id, d / math.Sqrt(nv*nq)})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].s != all[j].s {
			return all[i].s > all[j].s
		}
		return all[i].id < all[j].id
	})
	ids := make([]string, len(all))
	for i, a := range all {
		ids[i] = a.id
	}
	return ids
}

func TestTheScanRanksLikeTheBruteForceReference(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	const dim = 24
	m, _ := vecindex.NewMatrix(dim)
	rows := map[string][]float32{}
	for i := 0; i < 400; i++ {
		id := fmt.Sprintf("row-%03d", i)
		rows[id] = randVec(r, dim)
		if err := m.Set(id, rows[id]); err != nil {
			t.Fatal(err)
		}
	}
	for n := 0; n < 40; n++ {
		q := randVec(r, dim)
		want := brute(rows, q, nil)
		got, err := m.Search(q, 10, nil)
		if err != nil {
			t.Fatal(err)
		}
		for i, g := range got {
			if g.ID != want[i] {
				t.Fatalf("query %d rank %d: %s, want %s", n, i, g.ID, want[i])
			}
		}
		if len(got) != 10 {
			t.Fatalf("k=10 returned %d", len(got))
		}
		all, _ := m.Search(q, 0, nil)
		if len(all) != 400 || all[0].ID != want[0] {
			t.Fatalf("k=0 is every row, best first: %d rows", len(all))
		}
	}
}

func TestTheFilterIsAppliedBeforeTheTopK(t *testing.T) {
	m, _ := vecindex.NewMatrix(2)
	// ten hidden rows point exactly at the query; three visible ones are far
	for i := 0; i < 10; i++ {
		_ = m.Set(fmt.Sprintf("hidden-%d", i), []float32{1, 0})
	}
	_ = m.Set("visible-a", []float32{0, 1})
	_ = m.Set("visible-b", []float32{-1, 1})
	_ = m.Set("visible-c", []float32{-1, 0})
	allow := func(id string) bool { return id[0] == 'v' }
	got, err := m.Search([]float32{1, 0}, 3, allow)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("a filter before the top k fills the page from what is visible: got %d rows", len(got))
	}
	for _, g := range got {
		if !allow(g.ID) {
			t.Fatalf("%s is hidden and was returned", g.ID)
		}
	}
	want := []string{"visible-a", "visible-b", "visible-c"}
	for i, g := range got {
		if g.ID != want[i] {
			t.Fatalf("rank %d = %s, want %s", i, g.ID, want[i])
		}
	}
}

func TestTiesBreakByID(t *testing.T) {
	m, _ := vecindex.NewMatrix(2)
	for _, id := range []string{"c", "a", "b"} {
		_ = m.Set(id, []float32{3, 4}) // the same direction: the same score
	}
	got, _ := m.Search([]float32{3, 4}, 0, nil)
	if got[0].ID != "a" || got[1].ID != "b" || got[2].ID != "c" {
		t.Fatalf("ties by id: %v", got)
	}
	if got[0].Score < 0.999999 || got[0].Score > 1.000001 {
		t.Fatalf("the cosine of a vector with itself is 1, got %v", got[0].Score)
	}
}

func TestSetReplacesAndDeleteRemoves(t *testing.T) {
	m, _ := vecindex.NewMatrix(2)
	_ = m.Set("a", []float32{1, 0})
	_ = m.Set("b", []float32{0, 1})
	_ = m.Set("c", []float32{1, 1})
	_ = m.Set("a", []float32{0, 2}) // replaced: now the same direction as b
	if m.Len() != 3 {
		t.Fatalf("len = %d after a replace", m.Len())
	}
	got, _ := m.Search([]float32{0, 1}, 0, nil)
	if got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("a replaced row ranks by its new vector: %v", got)
	}
	if !m.Delete("a") || m.Delete("a") {
		t.Fatal("Delete reports whether there was a row")
	}
	if m.Has("a") || m.Len() != 2 {
		t.Fatal("a deleted row is gone")
	}
	got, _ = m.Search([]float32{0, 1}, 0, nil)
	if len(got) != 2 || got[0].ID != "b" {
		t.Fatalf("after a delete: %v", got)
	}
	// the row swapped into the hole still answers to its own id
	if !m.Delete("b") || !m.Has("c") {
		t.Fatal("deleting a row leaves the others")
	}
	got, _ = m.Search([]float32{1, 1}, 1, nil)
	if got[0].ID != "c" {
		t.Fatalf("the swapped row: %v", got)
	}
}

func TestAMatrixRefusesWhatItCannotScore(t *testing.T) {
	if _, err := vecindex.NewMatrix(0); !errors.Is(err, vecindex.ErrDim) {
		t.Errorf("dim 0: %v", err)
	}
	m, _ := vecindex.NewMatrix(3)
	cases := map[string]struct {
		v    []float32
		want error
	}{
		"short":    {[]float32{1, 2}, vecindex.ErrDim},
		"long":     {[]float32{1, 2, 3, 4}, vecindex.ErrDim},
		"NaN":      {[]float32{1, float32(math.NaN()), 0}, vecindex.ErrNonFinite},
		"Inf":      {[]float32{float32(math.Inf(1)), 0, 0}, vecindex.ErrNonFinite},
		"no angle": {[]float32{0, 0, 0}, vecindex.ErrZero},
	}
	for name, c := range cases {
		if err := m.Set("x", c.v); !errors.Is(err, c.want) {
			t.Errorf("%s: Set err = %v, want %v", name, err, c.want)
		}
		if _, err := m.Search(c.v, 1, nil); !errors.Is(err, c.want) {
			t.Errorf("%s: Search err = %v, want %v", name, err, c.want)
		}
	}
	if m.Len() != 0 || m.Has("x") {
		t.Fatal("a refused vector leaves the matrix as it was")
	}
}

func TestSizeCountsTheRows(t *testing.T) {
	m, _ := vecindex.NewMatrix(8)
	for i := 0; i < 5; i++ {
		_ = m.Set(fmt.Sprint(i), []float32{1, 2, 3, 4, 5, 6, 7, 8})
	}
	if m.Size() != 5*8*4 {
		t.Fatalf("size = %d", m.Size())
	}
	m.Delete("0")
	if m.Size() != 4*8*4 {
		t.Fatalf("size after a delete = %d", m.Size())
	}
}

func TestCosineAndNormalize(t *testing.T) {
	c, err := vecindex.Cosine([]float32{1, 0}, []float32{1, 1})
	if err != nil || math.Abs(c-math.Sqrt2/2) > 1e-6 {
		t.Fatalf("cosine = %v %v", c, err)
	}
	if _, err := vecindex.Cosine([]float32{1}, []float32{1, 2}); !errors.Is(err, vecindex.ErrDim) {
		t.Fatalf("mixed dimensions: %v", err)
	}
	u, _ := vecindex.Normalize([]float32{3, 4})
	if math.Abs(float64(u[0])-0.6) > 1e-6 || math.Abs(float64(u[1])-0.8) > 1e-6 {
		t.Fatalf("normalize = %v", u)
	}
}

func TestTheScanIsDeterministicAcrossRuns(t *testing.T) {
	build := func() []vecindex.Scored {
		r := rand.New(rand.NewSource(99))
		m, _ := vecindex.NewMatrix(33)
		for i := 0; i < 200; i++ {
			_ = m.Set(fmt.Sprint("r", i), randVec(r, 33))
		}
		got, _ := m.Search(randVec(r, 33), 20, nil)
		return got
	}
	a, b := build(), build()
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("rank %d differs between runs: %v %v", i, a[i], b[i])
		}
	}
}
