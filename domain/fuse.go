package domain

import (
	"context"
	"math"
	"sort"
)

// RankedList is one ranking of documents, best first. Only the order counts:
// a Match's Score and Rank in an input list are ignored.
type RankedList []Match

// Fuser merges rankings into one (docs/2026-12-26-design-embeddings.md §7.1,
// §12.1): the lexical list and the vector list of a hybrid search. It is pure
// and deterministic for a given input; one that calls a model (a re-ranker)
// takes a context and may fail, and a failure falls back to the default.
// Implementations pass domain/fusetest.Run.
type Fuser interface {
	// Fuse returns the lists as one ranking, best first, ranked from 1, at
	// most k long (0: all of it). weights has one weight a list, or is empty
	// for all 1; a list of weight 0 ranks nothing. A document that is in
	// more than one list is counted once.
	Fuse(ctx context.Context, lists []RankedList, weights []float64, k int) ([]Match, error)
}

// RRFConstant is the 60 of Cormack, Clarke and Büttcher's reciprocal rank
// fusion.
const RRFConstant = 60

// RRF is reciprocal rank fusion: a document's score is the sum over the lists
// it is in of weight / (60 + its rank in that list).
type RRF struct{}

// Fuse implements Fuser. A document's terms are added smallest first, so the
// sum does not depend on the order the lists came in, and ties break by ID:
// the same lists make the same ranking on every machine and every run.
func (RRF) Fuse(ctx context.Context, lists []RankedList, weights []float64, k int) ([]Match, error) {
	if err := checkFuse(lists, weights, k); err != nil {
		return nil, err
	}
	terms := map[string][]float64{}
	for li, l := range lists {
		w := 1.0
		if len(weights) > 0 {
			w = weights[li]
		}
		if w == 0 {
			continue
		}
		seen := map[string]bool{}
		place := 0
		for _, m := range l {
			if seen[m.ID] {
				continue
			}
			seen[m.ID] = true
			place++
			terms[m.ID] = append(terms[m.ID], w/float64(RRFConstant+place))
		}
	}
	out := make([]Match, 0, len(terms))
	for id, ts := range terms {
		sort.Float64s(ts)
		var sum float64
		for _, x := range ts {
			sum += x
		}
		out = append(out, Match{ID: id, Score: sum})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ID < out[j].ID
	})
	if k > 0 && len(out) > k {
		out = out[:k]
	}
	for i := range out {
		out[i].Rank = i + 1
	}
	return out, nil
}

// checkFuse is the input every fuser refuses alike: a weight for each list or
// none, each finite and not negative, and a k that is not negative.
func checkFuse(lists []RankedList, weights []float64, k int) error {
	if k < 0 {
		return Invalid("fuse: k must not be negative", Detail{Field: "k", Message: "must be 0 (all) or more"})
	}
	if len(weights) != 0 && len(weights) != len(lists) {
		return Invalid("fuse: there must be one weight a list, or none", Detail{Field: "weights", Message: "one per list, or none"})
	}
	for _, w := range weights {
		if math.IsNaN(w) || math.IsInf(w, 0) || w < 0 {
			return Invalid("fuse: a weight must be finite and not negative", Detail{Field: "weights", Message: "finite and not negative"})
		}
	}
	return nil
}

// DefaultFuser is the fuser a node has when none was given: RRF.
func DefaultFuser() Fuser { return RRF{} }

// FuseOrDefault fuses with f and, when f fails, with RRF, reporting that it
// did. An error comes back only when the default refuses the input too.
func FuseOrDefault(ctx context.Context, f Fuser, lists []RankedList, weights []float64, k int) (out []Match, fellBack bool, err error) {
	if f == nil {
		out, err = RRF{}.Fuse(ctx, lists, weights, k)
		return out, false, err
	}
	if out, err = f.Fuse(ctx, lists, weights, k); err == nil {
		return out, false, nil
	}
	out, err = RRF{}.Fuse(ctx, lists, weights, k)
	return out, true, err
}
