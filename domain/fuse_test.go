package domain_test

import (
	"context"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/fusetest"
)

func TestRRFHoldsTheFusionContract(t *testing.T) {
	fusetest.Run(t, domain.RRF{})
}

func TestTheDefaultFuserIsRRF(t *testing.T) {
	assert.Equal(t, domain.RRF{}, domain.DefaultFuser())
	assert.Equal(t, 60, domain.RRFConstant)
}

// rrf is the formula, written a second time: the sum over the lists of
// weight / (60 + place), a document counted once a list at its first place.
func rrf(lists []domain.RankedList, w []float64) map[string]float64 {
	out := map[string]float64{}
	for li, l := range lists {
		seen := map[string]bool{}
		place := 0
		for _, m := range l {
			if seen[m.ID] {
				continue
			}
			seen[m.ID] = true
			place++
			weight := 1.0
			if w != nil {
				weight = w[li]
			}
			if weight > 0 {
				out[m.ID] += weight / float64(60+place)
			}
		}
	}
	return out
}

func TestRRFScoresAreTheFormulaForAnyLists(t *testing.T) {
	r := domain.SeededRandom(11)
	for n := 0; n < 300; n++ {
		lists := make([]domain.RankedList, 1+r.Intn(4))
		w := make([]float64, len(lists))
		for i := range lists {
			l := make(domain.RankedList, r.Intn(14))
			for j := range l {
				l[j] = domain.Match{ID: string(rune('a' + r.Intn(10)))} // duplicates happen
			}
			lists[i], w[i] = l, float64(r.Intn(4))
		}
		want := rrf(lists, w)
		got, err := domain.RRF{}.Fuse(context.Background(), lists, w, 0)
		require.NoError(t, err)
		require.Len(t, got, len(want))
		for _, m := range got {
			assert.InDelta(t, want[m.ID], m.Score, 1e-12, m.ID)
		}
	}
}

func TestRRFOfTheTextbookExample(t *testing.T) {
	a := fusetest.List("d1", "d2", "d3")
	b := fusetest.List("d3", "d1", "d4")
	got, err := domain.RRF{}.Fuse(context.Background(), []domain.RankedList{a, b}, nil, 0)
	require.NoError(t, err)
	require.Equal(t, []string{"d1", "d3", "d2", "d4"}, fusetest.IDs(got))
	assert.InDelta(t, 1.0/61+1.0/62, got[0].Score, 1e-15)
	assert.InDelta(t, 1.0/63+1.0/61, got[1].Score, 1e-15)
	assert.InDelta(t, 1.0/62, got[2].Score, 1e-15)
	assert.InDelta(t, 1.0/63, got[3].Score, 1e-15)
}

func TestRRFScoresAreTheSameInAnyOrderOfTheLists(t *testing.T) {
	// three terms do not add the same in every order; the sum is made in one
	lists := []domain.RankedList{fusetest.List("a", "b", "c"), fusetest.List("c", "b", "a"), fusetest.List("b", "c", "a")}
	want, err := domain.RRF{}.Fuse(context.Background(), lists, nil, 0)
	require.NoError(t, err)
	for _, p := range [][]int{{0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		got, _ := domain.RRF{}.Fuse(context.Background(), []domain.RankedList{lists[p[0]], lists[p[1]], lists[p[2]]}, nil, 0)
		for i := range want {
			assert.Equal(t, math.Float64bits(want[i].Score), math.Float64bits(got[i].Score))
		}
	}
}

func TestAFuserThatFailsFallsBackToRRF(t *testing.T) {
	lists := []domain.RankedList{fusetest.List("a", "b"), fusetest.List("b", "c")}
	f := &fusetest.Failing{}
	got, fell, err := domain.FuseOrDefault(context.Background(), f, lists, nil, 0)
	require.NoError(t, err)
	assert.True(t, fell)
	assert.Equal(t, 1, f.Calls)
	want, _ := domain.RRF{}.Fuse(context.Background(), lists, nil, 0)
	assert.Equal(t, want, got)

	got, fell, err = domain.FuseOrDefault(context.Background(), domain.RRF{}, lists, nil, 0)
	require.NoError(t, err)
	assert.False(t, fell)
	assert.Equal(t, want, got)

	got, fell, err = domain.FuseOrDefault(context.Background(), nil, lists, nil, 0)
	require.NoError(t, err)
	assert.False(t, fell, "no fuser is the default, not a fallback")
	assert.Equal(t, want, got)
}

func TestTheFallbackStillRefusesBadInput(t *testing.T) {
	_, _, err := domain.FuseOrDefault(context.Background(), &fusetest.Failing{}, []domain.RankedList{fusetest.List("a")}, []float64{1, 2}, 0)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams))
}
