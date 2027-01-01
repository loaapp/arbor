package migratetest

import (
	"fmt"
	"sort"

	"github.com/loaapp/arbor/domain"
)

// The routine rules of design §6 (wave M6): under skew the database holds
// release R+1's routines while release R's nodes call them, so every routine
// release R has keeps its name, argument types, input parameters and result
// in release R+1 (a change of any of them is a new routine under a new name
// in R+1's expand, and the old one is dropped by a contract of R+2).

// RetainedRoutines lists the routines of prev (the Postgres shape of a
// release's last kernel version) that next (the following release's) lacks
// or holds under another signature.
func RetainedRoutines(prev, next Shape) []string {
	var keys []string
	for k := range prev.Routines {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		got, ok := next.Routines[k]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("routine %s is missing", k))
		case got != prev.Routines[k]:
			out = append(out, fmt.Sprintf("routine %s changed its signature: was %s, is %s", k, prev.Routines[k], got))
		}
	}
	return out
}

// ReleaseRoutineProblems is RetainedRoutines for every pair of adjacent
// releases the lock names, read from the shape documents (name to bytes) of
// the store on Postgres: the last version of each release is the release's
// shape. A release with no document for its last version, and a lock with
// fewer than two named releases, has nothing to compare (the golden shapes
// are cut with the baseline, wave M8).
func ReleaseRoutineProblems(lock []LockEntry, store string, shapes map[string][]byte) []string {
	var ms []domain.Migration
	last := map[string]int{} // release -> its last version of store
	for _, e := range lock {
		if e.Store != store || e.Release == Unreleased {
			continue
		}
		ms = append(ms, domain.Migration{Store: store, Version: e.Version, Release: e.Release})
		if e.Version > last[e.Release] {
			last[e.Release] = e.Version
		}
	}
	rel := domain.ReleasesOf(ms)
	var out []string
	for i := 1; i < len(rel); i++ {
		load := func(release string) (Shape, error) {
			name := ShapeFileName(store, domain.DriverPostgres, last[release])
			b, ok := shapes[name]
			if !ok {
				return Shape{}, fmt.Errorf("no shape document %s", name)
			}
			return ParseShape(b)
		}
		prev, err := load(rel[i-1])
		if err != nil {
			out = append(out, fmt.Sprintf("release %s: %v", rel[i-1], err))
			continue
		}
		next, err := load(rel[i])
		if err != nil {
			out = append(out, fmt.Sprintf("release %s: %v", rel[i], err))
			continue
		}
		for _, p := range RetainedRoutines(prev, next) {
			out = append(out, fmt.Sprintf("%s to %s: %s", rel[i-1], rel[i], p))
		}
	}
	return out
}
