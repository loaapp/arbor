package vecindex_test

import (
	"bytes"
	"errors"
	"math"
	"math/rand"
	"reflect"
	"testing"
	"testing/quick"

	"github.com/loaapp/arbor/vecindex"
)

// quickConfig is a seeded testing/quick run: the same cases on every machine.
func quickConfig(seed int64) *quick.Config {
	return &quick.Config{MaxCount: 500, Rand: rand.New(rand.NewSource(seed))}
}

func TestTheBlobOfAVectorIsItsFloatsLittleEndian(t *testing.T) {
	b, err := vecindex.Encode([]float32{1, -2, 0.5})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x00, 0x00, 0x80, 0x3f, 0x00, 0x00, 0x00, 0xc0, 0x00, 0x00, 0x00, 0x3f}
	if !bytes.Equal(b, want) {
		t.Fatalf("blob = % x, want % x", b, want)
	}
	if len(b) != vecindex.Bytes*3 {
		t.Fatalf("a blob is four bytes a component, got %d for 3", len(b))
	}
}

func TestEncodeThenDecodeReturnsTheSameBits(t *testing.T) {
	prop := func(v []float32) bool {
		for i, x := range v { // quick draws NaNs and infinities never, but be explicit
			if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
				v[i] = 0
			}
		}
		b, err := vecindex.Encode(v)
		if err != nil {
			return false
		}
		got, err := vecindex.Decode(b, len(v))
		if err != nil || len(got) != len(v) {
			return false
		}
		for i := range v {
			if math.Float32bits(got[i]) != math.Float32bits(v[i]) {
				return false
			}
		}
		b2, _ := vecindex.Encode(got)
		return bytes.Equal(b, b2)
	}
	if err := quick.Check(prop, quickConfig(1)); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeThenEncodeReturnsTheSameBytes(t *testing.T) {
	prop := func(raw []byte) bool {
		raw = raw[:len(raw)/4*4]
		v, err := vecindex.Decode(raw, -1)
		if err != nil {
			return errors.Is(err, vecindex.ErrNonFinite) // random bytes are sometimes a NaN
		}
		b, err := vecindex.Encode(v)
		return err == nil && bytes.Equal(b, raw)
	}
	if err := quick.Check(prop, quickConfig(2)); err != nil {
		t.Fatal(err)
	}
}

func TestNegativeZeroAndSubnormalsSurvive(t *testing.T) {
	v := []float32{float32(math.Copysign(0, -1)), math.SmallestNonzeroFloat32, math.MaxFloat32, -math.MaxFloat32}
	b, err := vecindex.Encode(v)
	if err != nil {
		t.Fatal(err)
	}
	got, err := vecindex.Decode(b, 4)
	if err != nil {
		t.Fatal(err)
	}
	for i := range v {
		if math.Float32bits(got[i]) != math.Float32bits(v[i]) {
			t.Fatalf("component %d: %x != %x", i, math.Float32bits(got[i]), math.Float32bits(v[i]))
		}
	}
}

func TestTheCodecRefusesWhatIsNotAVector(t *testing.T) {
	for name, v := range map[string][]float32{
		"NaN":  {1, float32(math.NaN())},
		"+Inf": {float32(math.Inf(1))},
		"-Inf": {0, 0, float32(math.Inf(-1))},
	} {
		if _, err := vecindex.Encode(v); !errors.Is(err, vecindex.ErrNonFinite) {
			t.Errorf("%s: Encode err = %v, want ErrNonFinite", name, err)
		}
	}
	nan := []byte{0x00, 0x00, 0xc0, 0x7f}
	if _, err := vecindex.Decode(nan, 1); !errors.Is(err, vecindex.ErrNonFinite) {
		t.Errorf("Decode of a NaN: err = %v", err)
	}
	if _, err := vecindex.Decode([]byte{1, 2, 3}, -1); !errors.Is(err, vecindex.ErrBlob) {
		t.Errorf("a blob that is not whole floats: err = %v", err)
	}
	b, _ := vecindex.Encode([]float32{1, 2, 3})
	if _, err := vecindex.Decode(b, 2); !errors.Is(err, vecindex.ErrBlob) {
		t.Errorf("a blob of another dimension than its row says: err = %v", err)
	}
	if v, err := vecindex.Decode(nil, 0); err != nil || len(v) != 0 {
		t.Errorf("an empty blob of dimension 0 is an empty vector: %v %v", v, err)
	}
}

func TestDecodeCopiesTheBlob(t *testing.T) {
	b, _ := vecindex.Encode([]float32{1, 2})
	v, _ := vecindex.Decode(b, 2)
	b[0] = 0xff
	if !reflect.DeepEqual(v, []float32{1, 2}) {
		t.Fatalf("a decoded vector shares the blob: %v", v)
	}
}
