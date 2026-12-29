package recryptmodules_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	qualitysealed "github.com/loaapp/arbor/module/quality/sealed"
	qualitysqlite "github.com/loaapp/arbor/module/quality/store/sqlite"
	"github.com/loaapp/arbor/module/quality/storetest"
)

const qcDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// qcRows writes rows of three scopes of the app "shop" (partition p1, p2, none)
// of every kind the module seals, through the sealed store.
func qcWrite(t *testing.T, s quality.Store) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, s.PutEval(ctx, storetest.SampleEval("shop", "refunds", 2, storetest.T0)))
	for i, part := range []string{"p1", "p2", ""} {
		id := "c" + string(rune('1'+i))
		c := storetest.SampleCase("shop", id, storetest.T0)
		c.Origin.Partition = part
		c.Origin.Prefix = ""
		c.Transcript = "PLANT-" + id
		require.NoError(t, s.CreateCase(ctx, c))

		run := storetest.SampleRun("shop", "r"+id, storetest.T0)
		pc := storetest.SampleCase("shop", "probe-"+id, storetest.T0)
		pc.Origin.Partition = part
		pc.Origin.Prefix = ""
		run.Probe = &quality.Probe{Case: pc}
		require.NoError(t, s.CreateRun(ctx, run))
		msg := "PLANT-error-" + id
		_, err := s.UpdateRun(ctx, "shop", run.ID, quality.RunUpdate{Status: quality.RunRunning,
			Summary:     json.RawMessage(`{"note":"PLANT-summary-` + id + `"}`),
			Error:       &msg,
			Resolutions: map[string]json.RawMessage{"front.prompt": json.RawMessage(`"PLANT-prompt-` + id + `"`), "b": json.RawMessage(`{"x":1}`)}})
		require.NoError(t, err)

		require.NoError(t, s.PutReplay(ctx, storetest.SampleReplay(run.ID, id, "base", storetest.T0).PlacedIn("shop", part)))

		g := storetest.SampleGrade("shop", "refunds", 2, "s-"+id, 5, storetest.T0)
		g.Partition = part
		require.NoError(t, s.PutGrade(ctx, g))

		m := storetest.SampleMatch("shop", "m1", "refunds", "s-"+id, 5, storetest.T0)
		m.Partition = part
		m.Reason = "PLANT-reason-" + id
		_, err = s.AddMatch(ctx, m)
		require.NoError(t, err)
	}
}

// qcRead is everything the module reads back, as JSON.
func qcRead(t *testing.T, s quality.Store) string {
	t.Helper()
	ctx := context.Background()
	var out []any
	cs, err := s.ListCases(ctx, "shop", quality.CaseFilter{})
	require.NoError(t, err)
	out = append(out, cs)
	rs, err := s.ListRuns(ctx, "shop", quality.RunFilter{})
	require.NoError(t, err)
	out = append(out, rs)
	for _, r := range rs {
		rp, err := s.ListReplays(ctx, r.ID)
		require.NoError(t, err)
		out = append(out, rp)
	}
	gs, err := s.ListGrades(ctx, "shop", "refunds", quality.GradeFilter{})
	require.NoError(t, err)
	out = append(out, gs)
	ms, err := s.ListMatches(ctx, "shop", quality.MatchFilter{})
	require.NoError(t, err)
	out = append(out, ms)
	b, err := json.Marshal(out)
	require.NoError(t, err)
	return string(b)
}

func TestQualityRecryptAgreesWithTheSealedStore(t *testing.T) {
	for _, scope := range []domain.ScopeKey{domain.PartitionScope("shop", "p1"), domain.PartitionScope("shop", "p2"), domain.AppScope("shop")} {
		t.Run(string(scope), func(t *testing.T) {
			ctx := context.Background()
			k := mcKernel(t)
			db := k.DB()
			rig := sealtest.New()
			inner, err := qualitysqlite.New(db)
			require.NoError(t, err)
			s := qualitysealed.Wrap(inner, rig.Sealer)
			tables := (&quality.Module{}).RecryptTables()

			qcWrite(t, s)
			readBefore := qcRead(t, s)
			require.Contains(t, readBefore, "PLANT-")
			before := mcDump(t, db, tables)
			assert.NotContains(t, strings.Join(qcValues(before), ""), "PLANT-", "nothing is in the clear")

			v, err := rig.Fake.Rotate(ctx, scope)
			require.NoError(t, err)
			require.Equal(t, 2, v)
			rig.Cipher.(domain.KeyForgetter).Forget(scope)

			env := &domain.RecryptEnv{Scope: scope, Plan: domain.RecryptPlan{Version: 2, Digest: 1}, Cipher: rig.Cipher}
			changed := mcRun(t, rig, db, "quality", tables, env)
			require.Positive(t, changed)
			after := mcDump(t, db, tables)
			mine := mcAssertConverted(t, before, after, scope, 2)
			// the case, the run, the replay, the grade and the match of the scope
			assert.GreaterOrEqual(t, mine, 4)

			assert.Zero(t, mcRun(t, rig, db, "quality", tables, env), "a second pass finds nothing to do")
			assert.Equal(t, readBefore, qcRead(t, s), "every read answers what it did")
		})
	}
}

func TestQualityRecryptFollowsAReplacedDigestKey(t *testing.T) {
	ctx := context.Background()
	k := mcKernel(t)
	db := k.DB()
	rig := sealtest.New()
	inner, err := qualitysqlite.New(db)
	require.NoError(t, err)
	s := qualitysealed.Wrap(inner, rig.Sealer)
	tables := (&quality.Module{}).RecryptTables()
	scope := domain.PartitionScope("shop", "p1")
	other := domain.PartitionScope("shop", "p2")

	mk := func(id, part string) {
		c := storetest.SampleCase("shop", id, storetest.T0)
		c.Origin.Partition = part
		c.Origin.Prefix = qcDigest
		if part == "p2" {
			c.Origin.Prefix = strings.Repeat("ab", 32)
		}
		require.NoError(t, s.CreateCase(ctx, c))
	}
	mk("c1", "p1")
	mk("c2", "p2")
	before := qcRead(t, s)
	rawBefore := mcDump(t, db, tables)

	_, err = rig.Fake.Rotate(ctx, scope)
	require.NoError(t, err)
	gen, err := rig.Fake.ReplaceDigestKey(ctx, scope)
	require.NoError(t, err)
	require.Equal(t, 2, gen)
	rig.Cipher.(domain.KeyForgetter).Forget(scope)

	newDigest := strings.Repeat("f", 64)
	refs := &qcRefs{rename: map[string]string{qcDigest: newDigest, "art_" + qcDigest: "art_" + newDigest}}
	env := &domain.RecryptEnv{Scope: scope, Plan: domain.RecryptPlan{Version: 2, Digest: 2, FromDigest: 1}, Cipher: rig.Cipher, Refs: refs}
	require.Positive(t, mcRun(t, rig, db, "quality", tables, env))

	var prefix1, prefix2 string
	require.NoError(t, db.QueryRow(`SELECT prefix FROM quality_case WHERE id = 'c1'`).Scan(&prefix1))
	require.NoError(t, db.QueryRow(`SELECT prefix FROM quality_case WHERE id = 'c2'`).Scan(&prefix2))
	assert.Equal(t, newDigest, prefix1, "the ref column names the new blob")
	assert.Equal(t, strings.Repeat("ab", 32), prefix2, "another scope's ref is left alone")
	assert.Contains(t, refs.homes, "quality~shop~p~p1~prefixes", "the blob is looked for in the origin partition's home")
	assert.NotContains(t, refs.homes, "quality~shop~p~p2~prefixes")
	var doc1 string
	require.NoError(t, db.QueryRow(`SELECT doc FROM quality_case WHERE id = 'c1'`).Scan(&doc1))
	assert.Contains(t, doc1, newDigest, "the clear head follows")
	assert.NotContains(t, doc1, qcDigest)

	after := mcDump(t, db, tables)
	for k, v := range rawBefore {
		if strings.Contains(v, string(other)) {
			assert.Equal(t, v, after[k])
		}
	}
	assert.Zero(t, mcRun(t, rig, db, "quality", tables, env))
	// the sealed whole opens, naming the new digest
	rig.Cipher.(domain.KeyForgetter).Forget(scope)
	cs, err := s.ListCases(ctx, "shop", quality.CaseFilter{})
	require.NoError(t, err)
	got := map[string]string{}
	for _, c := range cs {
		got[c.ID] = c.Origin.Prefix
		assert.Equal(t, "refund at the point "+c.ID, c.Name)
	}
	assert.Equal(t, newDigest, got["c1"])
	_ = before
}

func qcValues(m map[string]string) []string {
	var out []string
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// qcRefs renames the tokens it is told of, and keeps the homes it was asked in.
type qcRefs struct {
	rename map[string]string
	homes  []string
}

func (r *qcRefs) NewToken(_ context.Context, homes []string, token string) (string, error) {
	r.homes = append(r.homes, homes...)
	return r.rename[token], nil
}
