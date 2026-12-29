package recryptmodules_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/outbound"
	"github.com/loaapp/arbor/module/outbound/sealed"
	outsqlite "github.com/loaapp/arbor/module/outbound/store/sqlite"
	"github.com/loaapp/arbor/module/outbound/storetest"
)

func TestOutboundRecryptAgreesWithTheSealedStore(t *testing.T) {
	ctx := context.Background()
	sessions := map[string][2]string{"s1": {"app", "p1"}, "s2": {"app", "p2"}}
	db := osxKernel(t, sessions)
	rig := osxSessionRig(sessions)
	inner, err := outsqlite.New(db)
	require.NoError(t, err)
	s := sealed.Wrap(inner, rig.Sealer)

	at := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	for _, id := range []string{"s1", "s2"} {
		c := storetest.Cursor(id, "sms")
		c.App = "app"
		require.NoError(t, s.Open(ctx, c))
		require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: id, Ingress: "sms", Pos: 1, At: at, Status: 500, Error: "PLANT-" + id}, at))
	}
	readAll := func() ([]outbound.Cursor, []outbound.Attempt) {
		var cs []outbound.Cursor
		var as []outbound.Attempt
		for _, id := range []string{"s1", "s2"} {
			c, err := s.Cursors(ctx, outbound.CursorQuery{Session: id})
			require.NoError(t, err)
			cs = append(cs, c...)
			a, err := s.Attempts(ctx, id, 0)
			require.NoError(t, err)
			as = append(as, a...)
		}
		return cs, as
	}
	cs0, as0 := readAll()
	require.Len(t, cs0, 2)
	require.Len(t, as0, 2)

	tables := (*outbound.Module)(nil).RecryptTables()
	osxRecrypt(t, rig, db, "outbound", tables, domain.PartitionScope("app", "p1"))
	osxRecrypt(t, rig, db, "outbound", tables, domain.AppScope("app"))
	osxRecrypt(t, rig, db, "outbound", tables, domain.PartitionScope("app", "p2"))

	cs1, as1 := readAll()
	assert.Equal(t, cs0, cs1, "the store reads the same plaintext")
	assert.Equal(t, as0, as1)
}
