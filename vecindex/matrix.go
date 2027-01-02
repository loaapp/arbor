package vecindex

import (
	"fmt"
	"math"
	"sort"
)

// Matrix is the vectors of one scope held for an exact scan: one flat slice
// of unit vectors (each divided by its norm once, when it is set), so a query
// is a dot product per row and nothing else. It is the unit the module's
// per-scope cache keeps (docs/2026-12-26-design-embeddings.md §5.2). Not safe
// for concurrent writers; a reader may share it while nobody writes.
type Matrix struct {
	dim  int
	ids  []string
	unit []float32 // len(ids)*dim
	pos  map[string]int
}

// NewMatrix is an empty matrix of vectors of dim components.
func NewMatrix(dim int) (*Matrix, error) {
	if dim <= 0 {
		return nil, fmt.Errorf("%w: a matrix needs a positive dimension, not %d", ErrDim, dim)
	}
	return &Matrix{dim: dim, pos: map[string]int{}}, nil
}

// Grow makes room for n more rows, so a matrix loaded from a store in one
// pass is allocated once.
func (m *Matrix) Grow(n int) {
	if n <= 0 {
		return
	}
	ids := make([]string, len(m.ids), len(m.ids)+n)
	copy(ids, m.ids)
	m.ids = ids
	unit := make([]float32, len(m.unit), len(m.unit)+n*m.dim)
	copy(unit, m.unit)
	m.unit = unit
}

// Dim is the number of components of a row.
func (m *Matrix) Dim() int { return m.dim }

// Len is the number of rows.
func (m *Matrix) Len() int { return len(m.ids) }

// Size is the bytes the matrix's rows hold, what a cache bounded in bytes
// counts.
func (m *Matrix) Size() int { return len(m.unit) * Bytes }

// Has reports whether id has a row.
func (m *Matrix) Has(id string) bool { _, ok := m.pos[id]; return ok }

// IDs is the row ids in row order. Deleting swaps a row into the hole, so
// the order is not the order of insertion; a result never depends on it.
func (m *Matrix) IDs() []string { return append([]string(nil), m.ids...) }

// Set puts v under id, replacing the row of that id if there is one. The
// matrix keeps v's direction, not v. A vector of another dimension, with a
// component that is not finite, or with no direction is refused and leaves
// the matrix as it was.
func (m *Matrix) Set(id string, v []float32) error {
	u, err := unitOf(v, m.dim)
	if err != nil {
		return err
	}
	if i, ok := m.pos[id]; ok {
		copy(m.unit[i*m.dim:], u)
		return nil
	}
	m.pos[id] = len(m.ids)
	m.ids = append(m.ids, id)
	m.unit = append(m.unit, u...)
	return nil
}

// Delete removes the row of id, reporting whether there was one.
func (m *Matrix) Delete(id string) bool {
	i, ok := m.pos[id]
	if !ok {
		return false
	}
	last := len(m.ids) - 1
	if i != last {
		m.ids[i] = m.ids[last]
		m.pos[m.ids[i]] = i
		copy(m.unit[i*m.dim:(i+1)*m.dim], m.unit[last*m.dim:])
	}
	m.ids = m.ids[:last]
	m.unit = m.unit[:last*m.dim]
	delete(m.pos, id)
	return true
}

// Scored is a row and its cosine with the query.
type Scored struct {
	ID    string
	Score float64
}

// Search is the rows allow admits (nil: all) ranked by cosine with q,
// highest first, ties by id, at most k of them (k <= 0: all). The filter is
// applied before a row is scored, never to a top k afterwards, so a page is
// filled from what the caller may see and nothing else. Exact: every
// admitted row is scored.
func (m *Matrix) Search(q []float32, k int, allow func(id string) bool) ([]Scored, error) {
	u, err := unitOf(q, m.dim)
	if err != nil {
		return nil, err
	}
	var top []Scored
	for i, id := range m.ids {
		if allow != nil && !allow(id) {
			continue
		}
		s := Scored{ID: id, Score: float64(dot(u, m.unit[i*m.dim:(i+1)*m.dim]))}
		if k > 0 && len(top) == k && !better(s, top[k-1]) {
			continue
		}
		at := sort.Search(len(top), func(j int) bool { return better(s, top[j]) })
		top = append(top, Scored{})
		copy(top[at+1:], top[at:])
		top[at] = s
		if k > 0 && len(top) > k {
			top = top[:k]
		}
	}
	return top, nil
}

// better orders by score, highest first, then id.
func better(a, b Scored) bool {
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	return a.ID < b.ID
}

// Cosine is the cosine of the angle between a and b.
func Cosine(a, b []float32) (float64, error) {
	if len(a) != len(b) {
		return 0, fmt.Errorf("%w: %d and %d components", ErrDim, len(a), len(b))
	}
	ua, err := unitOf(a, len(a))
	if err != nil {
		return 0, err
	}
	ub, err := unitOf(b, len(b))
	if err != nil {
		return 0, err
	}
	return float64(dot(ua, ub)), nil
}

// Normalize is v divided by its norm: a copy of the vector's direction.
func Normalize(v []float32) ([]float32, error) { return unitOf(v, len(v)) }

func unitOf(v []float32, dim int) ([]float32, error) {
	if len(v) != dim {
		return nil, fmt.Errorf("%w: %d components, want %d", ErrDim, len(v), dim)
	}
	var sum float64
	for i, x := range v {
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("%w (component %d)", ErrNonFinite, i)
		}
		sum += f * f
	}
	if sum == 0 {
		return nil, ErrZero
	}
	norm := math.Sqrt(sum)
	u := make([]float32, dim)
	for i, x := range v {
		u[i] = float32(float64(x) / norm)
	}
	return u, nil
}

// dot is the inner product of two vectors of one length, in four lanes so
// the scan runs at the speed of the memory it reads. Every product is
// rounded to float32 before it is added (the explicit conversion stops a
// compiler from fusing it into an FMA, which arm64 does and amd64 does not),
// and the lanes are added in a fixed order: the same bits on every machine,
// so two machines rank a near tie alike.
func dot(a, b []float32) float32 {
	var s0, s1, s2, s3 float32
	n := len(a)
	b = b[:n]
	i := 0
	for ; i+4 <= n; i += 4 {
		s0 += float32(a[i] * b[i])
		s1 += float32(a[i+1] * b[i+1])
		s2 += float32(a[i+2] * b[i+2])
		s3 += float32(a[i+3] * b[i+3])
	}
	for ; i < n; i++ {
		s0 += float32(a[i] * b[i])
	}
	return (s0 + s1) + (s2 + s3)
}
