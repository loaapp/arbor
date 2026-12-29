package recryptmodules_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/schedules"
	"github.com/loaapp/arbor/module/schedules/sealed"
	schedsqlite "github.com/loaapp/arbor/module/schedules/store/sqlite"
)

func TestSchedulesRecryptAgreesWithTheSealedStore(t *testing.T) {
	ctx := context.Background()
	sessions := map[string][2]string{"s1": {"app", "p1"}, "s2": {"app", "p2"}}
	db := osxKernel(t, sessions)
	rig := osxSessionRig(sessions)
	inner, err := schedsqlite.New(db)
	require.NoError(t, err)
	s := sealed.Wrap(inner, rig.Sealer)

	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	next := now.Add(time.Hour)
	// one schedule's firings reach each partition's session; one fails with no session (the app's scope)
	for _, c := range []struct{ name, session string }{{"a", "s1"}, {"b", "s2"}, {"c", ""}} {
		_, err := s.Arm(ctx, "app", c.name, "every 1h", next, now)
		require.NoError(t, err)
		ok, err := s.Claim(ctx, "app", c.name, next, "n1", now.Add(time.Minute), now)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.Record(ctx, "n1", schedules.Firing{App: "app", Name: c.name, Tick: next, At: now, Outcome: domain.ScheduleFailed,
			Session: c.session, Error: "PLANT-" + c.name}, next, time.Time{}, 10))
	}
	read := func() ([]schedules.Run, []schedules.Firing) {
		rs, err := s.Runs(ctx, "app")
		require.NoError(t, err)
		var fs []schedules.Firing
		for _, n := range []string{"a", "b", "c"} {
			f, err := s.Firings(ctx, "app", n, 0)
			require.NoError(t, err)
			fs = append(fs, f...)
		}
		return rs, fs
	}
	rs0, fs0 := read()
	require.Len(t, rs0, 3)
	require.Len(t, fs0, 3)
	for _, r := range rs0 {
		assert.Contains(t, r.LastError, "PLANT-")
	}

	tables := (*schedules.Module)(nil).RecryptTables()
	osxRecrypt(t, rig, db, "schedules", tables, domain.PartitionScope("app", "p1"))
	osxRecrypt(t, rig, db, "schedules", tables, domain.AppScope("app"))
	osxRecrypt(t, rig, db, "schedules", tables, domain.PartitionScope("app", "p2"))

	rs1, fs1 := read()
	assert.Equal(t, rs0, rs1)
	assert.Equal(t, fs0, fs1)
}
