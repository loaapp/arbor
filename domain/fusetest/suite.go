// Package fusetest is the contract suite of the fusion seam
// (docs/2026-12-26-design-embeddings.md §12.1): Run holds every domain.Fuser to
// the same behaviour, so that "passes the suite" is what a conforming fuser
// is. Failing is a Fuser that always refuses, standing in for a re-ranker
// whose model is away.
package fusetest

import (
	"context"
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Run holds fuser to the contract: each group is a test of its own that
// fails alone and says what to fix. The groups that draw random lists draw
// them from domain.SeededRandom, so a failure is reproducible.
func Run(t *testing.T, fuser domain.Fuser) {
	t.Helper()
	groups := []struct {
		name string
		fn   func(*testing.T, domain.Fuser)
	}{
		{"OneListKeepsItsOrder", oneList},
		{"AChunkOnlyOneListHasKeepsItsPlaceAmongItsOwn", exclusiveOrder},
		{"AChunkInBothOutranksAChunkInOneAtTheSamePlace", bothOutrank},
		{"TheSameInputIsTheSameOutput", deterministic},
		{"TheOrderOfTheListsDoesNotMatter", listOrder},
		{"KBoundsTheResultAndZeroIsAll", kBounds},
		{"EmptyListsFuseToNothing", emptyLists},
		{"RanksAreFromOneAndScoresDoNotRise", ranksAndScores},
		{"ADuplicateInAListCountsAtItsFirstPlace", duplicates},
		{"WeightsDecide", weights},
		{"BadInputIsRefused", badInput},
		{"TheInputIsNotChanged", notChanged},
	}
	for _, g := range groups {
		t.Run(g.name, func(t *testing.T) { g.fn(t, fuser) })
	}
}

// List is a ranked list of the given ids.
func List(ids ...string) domain.RankedList {
	l := make(domain.RankedList, len(ids))
	for i, id := range ids {
		l[i] = domain.Match{ID: id, Rank: i + 1}
	}
	return l
}

// IDs are the ids of a result, in order.
func IDs(ms []domain.Match) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.ID
	}
	return out
}

func fuse(t *testing.T, f domain.Fuser, lists []domain.RankedList, w []float64, k int) []domain.Match {
	t.Helper()
	out, err := f.Fuse(context.Background(), lists, w, k)
	require.NoError(t, err)
	return out
}

// randomList is n distinct ids drawn from a pool of size pool, in a random
// order.
func randomList(r domain.Random, n, pool int) domain.RankedList {
	perm := make([]int, pool)
	for i := range perm {
		perm[i] = i
	}
	for i := pool - 1; i > 0; i-- {
		j := r.Intn(i + 1)
		perm[i], perm[j] = perm[j], perm[i]
	}
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("d%02d", perm[i])
	}
	return List(ids...)
}

func randomLists(r domain.Random) []domain.RankedList {
	ls := make([]domain.RankedList, 1+r.Intn(3))
	for i := range ls {
		ls[i] = randomList(r, r.Intn(12), 20)
	}
	return ls
}

func oneList(t *testing.T, f domain.Fuser) {
	r := domain.SeededRandom(1)
	for n := 0; n < 100; n++ {
		l := randomList(r, r.Intn(15), 30)
		got := fuse(t, f, []domain.RankedList{l}, nil, 0)
		assert.Equal(t, IDs(l), IDs(got), "one list fuses to itself")
	}
}

func exclusiveOrder(t *testing.T, f domain.Fuser) {
	r := domain.SeededRandom(2)
	for n := 0; n < 100; n++ {
		lists := randomLists(r)
		got := IDs(fuse(t, f, lists, nil, 0))
		at := map[string]int{}
		for i, id := range got {
			at[id] = i
		}
		for li, l := range lists {
			var only []string
			for _, m := range l {
				if !inOther(lists, li, m.ID) {
					only = append(only, m.ID)
				}
			}
			for i := 1; i < len(only); i++ {
				assert.Less(t, at[only[i-1]], at[only[i]], "%s is before %s in list %d and in no other", only[i-1], only[i], li)
			}
		}
	}
}

func inOther(lists []domain.RankedList, except int, id string) bool {
	for i, l := range lists {
		if i == except {
			continue
		}
		for _, m := range l {
			if m.ID == id {
				return true
			}
		}
	}
	return false
}

func bothOutrank(t *testing.T, f domain.Fuser) {
	// x is second in both lists; a is first in one only
	got := IDs(fuse(t, f, []domain.RankedList{List("a", "x", "b"), List("c", "x", "d")}, nil, 0))
	require.NotEmpty(t, got)
	assert.Equal(t, "x", got[0], "what both lists rank outranks what one ranks higher: %v", got)

	// the general case: a chunk in both lists, at the places (i, j), is ahead of
	// every chunk in one list only at a place no better than min(i, j)
	r := domain.SeededRandom(3)
	for n := 0; n < 150; n++ {
		lists := []domain.RankedList{randomList(r, 1+r.Intn(12), 20), randomList(r, 1+r.Intn(12), 20)}
		got := IDs(fuse(t, f, lists, nil, 0))
		at := map[string]int{}
		for i, id := range got {
			at[id] = i
		}
		for i, a := range lists[0] {
			for j, b := range lists[1] {
				if a.ID != b.ID {
					continue
				}
				best := min(i, j)
				for li, l := range lists {
					for k, m := range l {
						if k >= best && !inOther(lists, li, m.ID) {
							assert.Less(t, at[a.ID], at[m.ID], "%s is in both lists (places %d, %d) and %s only in list %d at %d: %v", a.ID, i+1, j+1, m.ID, li, k+1, got)
						}
					}
				}
			}
		}
	}
}

func deterministic(t *testing.T, f domain.Fuser) {
	r := domain.SeededRandom(4)
	for n := 0; n < 50; n++ {
		lists := randomLists(r)
		assert.Equal(t, fuse(t, f, lists, nil, 0), fuse(t, f, lists, nil, 0))
	}
	// a tie breaks by ID, not by anything that varies between runs
	got := IDs(fuse(t, f, []domain.RankedList{List("b"), List("a")}, nil, 0))
	assert.Equal(t, []string{"a", "b"}, got)
}

func listOrder(t *testing.T, f domain.Fuser) {
	r := domain.SeededRandom(5)
	for n := 0; n < 50; n++ {
		lists := []domain.RankedList{randomList(r, r.Intn(12), 20), randomList(r, r.Intn(12), 20), randomList(r, r.Intn(12), 20)}
		want := fuse(t, f, lists, nil, 0)
		for _, p := range [][]int{{0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
			permuted := []domain.RankedList{lists[p[0]], lists[p[1]], lists[p[2]]}
			assert.Equal(t, want, fuse(t, f, permuted, nil, 0), "equal weights: the lists' order is not a ranking")
		}
	}
}

func kBounds(t *testing.T, f domain.Fuser) {
	lists := []domain.RankedList{List("a", "b", "c", "d"), List("e", "a", "f")}
	all := fuse(t, f, lists, nil, 0)
	require.Len(t, all, 6)
	for k := 1; k <= 6; k++ {
		assert.Equal(t, IDs(all)[:k], IDs(fuse(t, f, lists, nil, k)), "k=%d is the head of all", k)
	}
	assert.Len(t, fuse(t, f, lists, nil, 100), 6, "k past the end is all")
}

func emptyLists(t *testing.T, f domain.Fuser) {
	for name, lists := range map[string][]domain.RankedList{
		"none":       nil,
		"one empty":  {nil},
		"all empty":  {List(), nil, List()},
		"empty list": {},
	} {
		got := fuse(t, f, lists, nil, 5)
		assert.NotNil(t, got, name)
		assert.Empty(t, got, name)
	}
	assert.Equal(t, []string{"a", "b"}, IDs(fuse(t, f, []domain.RankedList{nil, List("a", "b")}, nil, 0)), "an empty list beside a full one changes nothing")
}

func ranksAndScores(t *testing.T, f domain.Fuser) {
	r := domain.SeededRandom(6)
	for n := 0; n < 50; n++ {
		got := fuse(t, f, randomLists(r), nil, 0)
		for i, m := range got {
			assert.Equal(t, i+1, m.Rank)
			assert.False(t, math.IsNaN(m.Score) || math.IsInf(m.Score, 0))
			if i > 0 {
				assert.LessOrEqual(t, m.Score, got[i-1].Score)
			}
		}
		seen := map[string]bool{}
		for _, m := range got {
			assert.False(t, seen[m.ID], "%s twice", m.ID)
			seen[m.ID] = true
		}
	}
}

func duplicates(t *testing.T, f domain.Fuser) {
	got := IDs(fuse(t, f, []domain.RankedList{List("a", "b", "a", "c")}, nil, 0))
	assert.Equal(t, []string{"a", "b", "c"}, got)
	got = IDs(fuse(t, f, []domain.RankedList{List("a", "b", "a"), List("b")}, nil, 0))
	assert.Equal(t, []string{"b", "a"}, got, "b is in both lists, a only in one (its second place does not count)")
}

func weights(t *testing.T, f domain.Fuser) {
	lists := []domain.RankedList{List("a", "b"), List("c", "d")}
	assert.Equal(t, []string{"c", "d"}, IDs(fuse(t, f, lists, []float64{0, 1}, 0)), "a list of weight 0 ranks nothing")
	assert.Equal(t, []string{"a", "b"}, IDs(fuse(t, f, lists, []float64{1, 0}, 0)))
	got := IDs(fuse(t, f, lists, []float64{2, 1}, 0))
	assert.Equal(t, []string{"a", "b", "c", "d"}, got, "the heavier list leads")
	got = IDs(fuse(t, f, lists, []float64{1, 2}, 0))
	assert.Equal(t, []string{"c", "d", "a", "b"}, got)
	// scaling every weight changes no order
	r := domain.SeededRandom(7)
	for n := 0; n < 40; n++ {
		ls := []domain.RankedList{randomList(r, r.Intn(10), 15), randomList(r, r.Intn(10), 15)}
		assert.Equal(t, IDs(fuse(t, f, ls, []float64{1, 3}, 0)), IDs(fuse(t, f, ls, []float64{4, 12}, 0)))
		assert.Equal(t, IDs(fuse(t, f, ls, []float64{1, 1}, 0)), IDs(fuse(t, f, ls, nil, 0)), "no weights is all 1")
	}
}

func badInput(t *testing.T, f domain.Fuser) {
	lists := []domain.RankedList{List("a"), List("b")}
	for name, c := range map[string]struct {
		w []float64
		k int
	}{
		"too few weights":   {[]float64{1}, 0},
		"too many weights":  {[]float64{1, 1, 1}, 0},
		"a negative weight": {[]float64{1, -1}, 0},
		"a NaN weight":      {[]float64{1, math.NaN()}, 0},
		"an infinite":       {[]float64{math.Inf(1), 1}, 0},
		"a negative k":      {nil, -1},
	} {
		_, err := f.Fuse(context.Background(), lists, c.w, c.k)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%s: %v", name, err)
	}
}

func notChanged(t *testing.T, f domain.Fuser) {
	a, b := List("x", "y", "y", "z"), List("z", "q")
	ac, bc := slices.Clone(a), slices.Clone(b)
	w := []float64{1, 2}
	_ = fuse(t, f, []domain.RankedList{a, b}, w, 2)
	assert.Equal(t, ac, a)
	assert.Equal(t, bc, b)
	assert.Equal(t, []float64{1, 2}, w)
}

// Failing is a Fuser that refuses every call as unavailable, the way a
// re-ranker does when its model is away.
type Failing struct{ Calls int }

// Fuse implements domain.Fuser.
func (f *Failing) Fuse(ctx context.Context, lists []domain.RankedList, weights []float64, k int) ([]domain.Match, error) {
	f.Calls++
	return nil, domain.Unavailable("the re-ranker is away", nil)
}
