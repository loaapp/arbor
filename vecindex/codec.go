// Package vecindex is the library of search by meaning: a chunker that cuts
// text at its headings and by size, the float32 blob codec a vector is kept
// in, and an exact cosine scan over a matrix of vectors with a filter. It
// imports nothing of ours, beside textindex (docs/2026-12-26-design-embeddings.md
// §5.2, §11): each module that searches by meaning keeps its own vectors and
// shares this code, never a service.
package vecindex

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// The codec's errors; a caller wraps them into its own error model.
var (
	// ErrNonFinite is a vector holding NaN or an infinity.
	ErrNonFinite = errors.New("vecindex: a vector holds a value that is not finite")
	// ErrBlob is a blob whose length is not a whole number of float32s, or
	// not the dimension its row says.
	ErrBlob = errors.New("vecindex: a blob's length is not its dimension")
	// ErrDim is a vector of another dimension than the one it meets.
	ErrDim = errors.New("vecindex: a vector's dimension is not the matrix's")
	// ErrZero is a vector of zero length (every component zero): its cosine
	// is undefined.
	ErrZero = errors.New("vecindex: a vector has no direction (every component is zero)")
)

// Bytes is the size of one component in a blob.
const Bytes = 4

// Encode is v as a blob: each component's IEEE 754 binary32 bits, little
// endian, in order, with no header. The blob's length is four times the
// vector's dimension (docs/2026-12-26-design-embeddings.md §5.3: a row's
// model id says what the numbers mean, its length says how many there are).
// A component that is NaN or an infinity is refused. Encode of the same
// vector is the same bytes on every machine, and Decode returns the same
// bits, negative zero included.
func Encode(v []float32) ([]byte, error) {
	b := make([]byte, Bytes*len(v))
	for i, x := range v {
		if isNotFinite(x) {
			return nil, fmt.Errorf("%w (component %d)", ErrNonFinite, i)
		}
		binary.LittleEndian.PutUint32(b[i*Bytes:], math.Float32bits(x))
	}
	return b, nil
}

// Decode is a blob as a vector of dim components. A negative dim accepts the
// blob's own length; otherwise a blob of another length is refused, which is
// how a row whose dimension and bytes disagree is found. A non-finite
// component is refused.
func Decode(b []byte, dim int) ([]float32, error) {
	if len(b)%Bytes != 0 {
		return nil, fmt.Errorf("%w: %d bytes", ErrBlob, len(b))
	}
	n := len(b) / Bytes
	if dim >= 0 && n != dim {
		return nil, fmt.Errorf("%w: %d bytes is %d components, the row says %d", ErrBlob, len(b), n, dim)
	}
	v := make([]float32, n)
	for i := range v {
		x := math.Float32frombits(binary.LittleEndian.Uint32(b[i*Bytes:]))
		if isNotFinite(x) {
			return nil, fmt.Errorf("%w (component %d)", ErrNonFinite, i)
		}
		v[i] = x
	}
	return v, nil
}

func isNotFinite(x float32) bool {
	f := float64(x)
	return math.IsNaN(f) || math.IsInf(f, 0)
}
