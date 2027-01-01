package migratetest

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func shapeWith(routines map[string]string) Shape {
	s := NewShape("postgres")
	s.Routines = routines
	return s
}

func TestARoutineOfTheReleaseBeforeIsRetained(t *testing.T) {
	prev := shapeWith(map[string]string{"commit_step(text, bigint)": "f a, b -> void", "sweep()": "p  -> "})
	assert.Empty(t, RetainedRoutines(prev, shapeWith(map[string]string{
		"commit_step(text, bigint)": "f a, b -> void", "sweep()": "p  -> ", "commit_step_2(text)": "f a -> void",
	})), "a new routine beside the old ones is an expand")

	got := RetainedRoutines(prev, shapeWith(map[string]string{"commit_step(text, bigint)": "f a, b -> boolean"}))
	require.Len(t, got, 2)
	assert.Contains(t, got[0], "commit_step(text, bigint) changed its signature")
	assert.Contains(t, got[1], "sweep() is missing")
}

func TestEveryAdjacentPairOfReleasesRetainsItsRoutines(t *testing.T) {
	lock, err := ParseLock("kernel 1 baseline baseline v1.0.0 aa\nkernel 2 add expand v1.1.0 bb\nkernel 3 more expand v1.1.0 cc\nkernel 4 next expand unreleased dd\n")
	require.NoError(t, err)
	doc := func(r map[string]string) []byte { return shapeWith(r).JSON() }
	shapes := map[string][]byte{
		ShapeFileName("kernel", "postgres", 1): doc(map[string]string{"a()": "f  -> int"}),
		ShapeFileName("kernel", "postgres", 3): doc(map[string]string{"a()": "f  -> int", "b()": "f  -> int"}),
	}
	assert.Empty(t, ReleaseRoutineProblems(lock, "kernel", shapes), "v1.1.0's last version is 3, which keeps a()")

	shapes[ShapeFileName("kernel", "postgres", 3)] = doc(map[string]string{"b()": "f  -> int"})
	got := ReleaseRoutineProblems(lock, "kernel", shapes)
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "v1.0.0 to v1.1.0: routine a() is missing")

	delete(shapes, ShapeFileName("kernel", "postgres", 3))
	got = ReleaseRoutineProblems(lock, "kernel", shapes)
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "no shape document kernel-postgres-v3.json")

	only, err := ParseLock("kernel 1 baseline baseline unreleased aa\n")
	require.NoError(t, err)
	assert.Empty(t, ReleaseRoutineProblems(only, "kernel", nil), "no two releases: nothing to compare")
}
