package recryptmodules_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/host"
	codingsealed "github.com/loaapp/arbor/module/coding/sealed"
	codingsqlite "github.com/loaapp/arbor/module/coding/store/sqlite"
)

var qcT0 = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

type qcCoding struct {
	k     *sql.DB
	rig   *sealtest.Rig
	store *codingsealed.Store
}

// qcCodingWorld is a coding store over a database with three sessions of the
// app "app": s1 in partition p1, s2 in p2, s3 in none.
func qcCodingWorld(t *testing.T) qcCoding {
	t.Helper()
	k := mcKernel(t)
	db := k.DB()
	sessions := map[string][2]string{"s1": {"app", "p1"}, "s2": {"app", "p2"}, "s3": {"app", ""}}
	rows := map[string]domain.Session{}
	for id, ap := range sessions {
		mcSession(t, db, id, ap[0], ap[1])
		rows[id] = domain.Session{ID: id, App: ap[0], Partition: ap[1]}
	}
	rig := sealtest.NewWith(sealtest.Sessions{App: "app", Rows: rows})
	inner, err := codingsqlite.New(db)
	require.NoError(t, err)
	return qcCoding{k: db, rig: rig, store: codingsealed.Wrap(inner, rig.Sealer)}
}

func (w qcCoding) write(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	for _, sid := range []string{"s1", "s2", "s3"} {
		a := "w-" + sid
		_, _, err := w.store.Create(ctx, coding.Workspace{Actor: a, Session: sid, App: "app", Name: "ws", State: coding.StateOpen, OpenedAt: qcT0,
			Host: coding.HostPlacement{State: coding.HostLost, Reason: "PLANT-reason-" + sid, SaveCause: "PLANT-cause-" + sid, Generation: 1}})
		require.NoError(t, err)
		require.NoError(t, w.store.AddWait(ctx, host.Wait{ID: "k-" + sid, Actor: a, Session: sid, Process: "p", Pattern: "PLANT-pattern-" + sid, Deadline: qcT0}))
		_, _, err = w.store.RecordCall(ctx, coding.CallRecord{Actor: a, Session: sid, CallID: "c1", Holder: "n1", Until: qcT0.Add(time.Minute), At: qcT0, Attempts: 1})
		require.NoError(t, err)
		require.NoError(t, w.store.EndCall(ctx, a, "c1", "n1", "PLANT-outcome-"+sid))
		require.NoError(t, w.store.OweDestroy(ctx, coding.OwedDestroy{Backend: "docker", Handle: "h-" + sid, Actor: a, Session: sid, FirstFailure: qcT0, NextAttempt: qcT0, Cause: "PLANT-owed-" + sid}))
		require.NoError(t, w.store.RememberApproval(ctx, sid, "rm -rf /tmp/"+sid, "ana", qcT0))
	}
}

func (w qcCoding) read(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	var out []any
	for _, sid := range []string{"s1", "s2", "s3"} {
		ws, err := w.store.List(ctx, sid)
		require.NoError(t, err)
		waits, err := w.store.ListWaits(ctx, "w-"+sid)
		require.NoError(t, err)
		_, ok, err := w.store.Approval(ctx, sid, "rm -rf /tmp/"+sid)
		require.NoError(t, err)
		out = append(out, ws, waits, ok)
	}
	owed, err := w.store.OwedDestroys(ctx)
	require.NoError(t, err)
	out = append(out, owed)
	b, err := json.Marshal(out)
	require.NoError(t, err)
	return string(b)
}

func qcOutcomes(t *testing.T, w qcCoding) map[string]string {
	t.Helper()
	got := map[string]string{}
	rows, err := w.k.Query(`SELECT session, outcome FROM coding_call`)
	require.NoError(t, err)
	defer rows.Close()
	scopes := map[string]domain.ScopeKey{"s1": domain.PartitionScope("app", "p1"), "s2": domain.PartitionScope("app", "p2"), "s3": domain.AppScope("app")}
	for rows.Next() {
		var s, o string
		require.NoError(t, rows.Scan(&s, &o))
		plain, err := w.rig.Sealer.Open(context.Background(), scopes[s], "coding.call_outcome", o)
		require.NoError(t, err)
		got[s] = plain
	}
	return got
}

func TestCodingRecryptAgreesWithTheSealedStore(t *testing.T) {
	for _, scope := range []domain.ScopeKey{domain.PartitionScope("app", "p1"), domain.PartitionScope("app", "p2"), domain.AppScope("app")} {
		t.Run(string(scope), func(t *testing.T) {
			ctx := context.Background()
			w := qcCodingWorld(t)
			tables := (&coding.Module{}).RecryptTables()
			w.write(t)
			readBefore := w.read(t)
			require.Contains(t, readBefore, "PLANT-")
			before := mcDump(t, w.k, tables)
			assert.NotContains(t, strings.Join(qcValues(before), ""), "PLANT-")

			v, err := w.rig.Fake.Rotate(ctx, scope)
			require.NoError(t, err)
			require.Equal(t, 2, v)
			w.rig.Cipher.(domain.KeyForgetter).Forget(scope)

			env := &domain.RecryptEnv{Scope: scope, Plan: domain.RecryptPlan{Version: 2, Digest: 1}, Cipher: w.rig.Cipher}
			require.Positive(t, mcRun(t, w.rig, w.k, "coding", tables, env))
			after := mcDump(t, w.k, tables)
			// the workspace, the call, the wait and the owed destroy of the scope's session
			assert.Equal(t, 4, mcAssertConverted(t, before, after, scope, 2))

			assert.Zero(t, mcRun(t, w.rig, w.k, "coding", tables, env))
			assert.Equal(t, readBefore, w.read(t))
			assert.Equal(t, map[string]string{"s1": "PLANT-outcome-s1", "s2": "PLANT-outcome-s2", "s3": "PLANT-outcome-s3"}, qcOutcomes(t, w))
		})
	}
}

// A replaced digest key cannot name an approval again: the scope's are
// deleted, the others stay, and the rest is re-sealed as before.
func TestCodingRecryptDropsTheApprovalsOfAReplacedDigestKey(t *testing.T) {
	ctx := context.Background()
	w := qcCodingWorld(t)
	tables := (&coding.Module{}).RecryptTables()
	w.write(t)
	scope := domain.PartitionScope("app", "p1")

	_, err := w.rig.Fake.Rotate(ctx, scope)
	require.NoError(t, err)
	gen, err := w.rig.Fake.ReplaceDigestKey(ctx, scope)
	require.NoError(t, err)
	require.Equal(t, 2, gen)
	w.rig.Cipher.(domain.KeyForgetter).Forget(scope)

	env := &domain.RecryptEnv{Scope: scope, Plan: domain.RecryptPlan{Version: 2, Digest: 2, FromDigest: 1}, Cipher: w.rig.Cipher, Refs: &qcRefs{}}
	require.Positive(t, mcRun(t, w.rig, w.k, "coding", tables, env))

	count := func(session string) (n int) {
		require.NoError(t, w.k.QueryRow(`SELECT COUNT(*) FROM coding_approval WHERE session = ?`, session).Scan(&n))
		return n
	}
	assert.Zero(t, count("s1"), "the scope's approvals are gone")
	assert.Equal(t, 1, count("s2"))
	assert.Equal(t, 1, count("s3"))
	_, ok, err := w.store.Approval(ctx, "s1", "rm -rf /tmp/s1")
	require.NoError(t, err)
	assert.False(t, ok, "the next ask makes one again")
	// the rest of the scope was re-sealed
	ws, err := w.store.Get(ctx, "w-s1")
	require.NoError(t, err)
	assert.Equal(t, "PLANT-reason-s1", ws.Host.Reason)
	var raw string
	require.NoError(t, w.k.QueryRow(`SELECT host_reason FROM coding_workspace WHERE actor = 'w-s1'`).Scan(&raw))
	sv, err := domain.ParseSealed(raw)
	require.NoError(t, err)
	assert.Equal(t, 2, sv.Version)
}

// The classes of the spec are the decorator's.
func TestCodingRecryptClassesAreTheDecoratorsOwn(t *testing.T) {
	w := qcCodingWorld(t)
	w.write(t)
	ctx := context.Background()
	scope := domain.PartitionScope("app", "p1")
	for _, c := range []struct{ table, col, where, class string }{
		{"coding_workspace", "host_reason", "actor = 'w-s1'", codingsealed.ClassHostReason},
		{"coding_workspace", "host_save_cause", "actor = 'w-s1'", codingsealed.ClassSaveCause},
		{"coding_call", "outcome", "actor = 'w-s1'", codingsealed.ClassOutcome},
		{"coding_wait", "pattern", "id = 'k-s1'", codingsealed.ClassPattern},
		{"coding_owed_destroy", "cause", "handle = 'h-s1'", codingsealed.ClassOwedCause},
	} {
		var raw string
		require.NoError(t, w.k.QueryRow(`SELECT `+c.col+` FROM `+c.table+` WHERE `+c.where).Scan(&raw))
		_, err := w.rig.Sealer.Open(ctx, scope, c.class, raw)
		require.NoError(t, err, c.table+"."+c.col)
		var spec string
		for _, tb := range (&coding.Module{}).RecryptTables() {
			if tb.Name != c.table {
				continue
			}
			for _, col := range tb.Columns {
				if col.Name == c.col {
					spec = col.Class(nil, "")
				}
			}
		}
		assert.Equal(t, c.class, spec, c.table+"."+c.col)
	}
}
