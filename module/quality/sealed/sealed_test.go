package sealed_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/sealed"
	"github.com/loaapp/arbor/module/quality/store/memory"
	"github.com/loaapp/arbor/module/quality/storetest"
)

const plant = "PLANT-the-customers-card-4111-1111"

func rig(t *testing.T) (*sealtest.Rig, *memory.Store, *sealed.Store) {
	t.Helper()
	r := sealtest.New()
	inner := memory.New()
	return r, inner, sealed.Wrap(inner, r.Sealer)
}

func raw(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

func TestNoPlaintextReachesTheStore(t *testing.T) {
	ctx := context.Background()
	_, inner, s := rig(t)

	require.NoError(t, s.CreateRun(ctx, storetest.SampleRun("shop", "r1", storetest.T0)))
	require.NoError(t, s.PutReplay(ctx, storetest.SampleReplay("r1", "c1", "base", storetest.T0)))
	_, err := s.AddMatch(ctx, quality.Match{App: "shop", Monitor: "m", Eval: "refunds", Version: 1, Session: "s1", Partition: "p1", Reason: plant, Error: plant,
		MatchedAt: storetest.T0, Status: "pending"})
	require.NoError(t, err)
	msg := plant
	_, err = s.UpdateRun(ctx, "shop", "r1", quality.RunUpdate{Status: quality.RunRunning, Summary: json.RawMessage(`{"note":"` + plant + `"}`), Error: &msg})
	require.NoError(t, err)

	// what the store holds
	run, err := inner.GetRun(ctx, "shop", "r1")
	require.NoError(t, err)
	assert.NotContains(t, raw(t, run), "PLANT")
	assert.NotContains(t, run.Error, "PLANT")
	rs, err := inner.ListReplays(ctx, "r1")
	require.NoError(t, err)
	assert.NotContains(t, raw(t, rs), "front step", "the transcript is sealed")
	assert.NotContains(t, raw(t, rs), "it ships Monday")
	ms, err := inner.ListMatches(ctx, "shop", quality.MatchFilter{})
	require.NoError(t, err)
	assert.NotContains(t, raw(t, ms), "PLANT")
	assert.Equal(t, "pending", ms[0].Status, "the head stays clear")

	// what a reader gets
	got, err := s.GetRun(ctx, "shop", "r1")
	require.NoError(t, err)
	assert.Equal(t, plant, got.Error)
	assert.JSONEq(t, `{"note":"`+plant+`"}`, string(got.Summary))
	assert.Equal(t, quality.RunRunning, got.Status)
	rps, err := s.ListReplays(ctx, "r1")
	require.NoError(t, err)
	assert.Equal(t, storetest.SampleReplay("r1", "c1", "base", storetest.T0).Transcript, rps[0].Transcript)
	mm, err := s.ListMatches(ctx, "shop", quality.MatchFilter{})
	require.NoError(t, err)
	assert.Equal(t, plant, mm[0].Reason)
	assert.Equal(t, plant, mm[0].Error)
}

func TestARowIsSealedUnderThePartitionItsOriginNames(t *testing.T) {
	ctx := context.Background()
	r, inner, s := rig(t)
	c := storetest.SampleCase("shop", "c1", storetest.T0)
	c.Origin.Partition = "vale"
	c.Transcript = plant
	require.NoError(t, s.CreateCase(ctx, c))
	rc, err := inner.GetCase(ctx, "shop", "c1")
	require.NoError(t, err)
	parsed, err := domain.ParseSealed(rc.Enc())
	require.NoError(t, err)
	assert.Equal(t, domain.PartitionScope("shop", "vale"), parsed.Scope)

	c2 := storetest.SampleCase("shop", "c2", storetest.T0)
	c2.Origin.Partition = ""
	require.NoError(t, s.CreateCase(ctx, c2))
	rc2, _ := inner.GetCase(ctx, "shop", "c2")
	parsed, err = domain.ParseSealed(rc2.Enc())
	require.NoError(t, err)
	assert.Equal(t, domain.AppScope("shop"), parsed.Scope)

	// the partition's key destroyed: the case no longer opens, its head still reads
	require.NoError(t, r.Cipher.Destroy(ctx, domain.PartitionScope("shop", "vale")))
	_, err = s.GetCase(ctx, "shop", "c1")
	assert.True(t, domain.HasCode(err, "not_found.cipher_key"), "%v", err)
	_, err = s.GetCase(ctx, "shop", "c2")
	assert.NoError(t, err, "another scope is not touched")
}

func TestAPlainRowIsRefused(t *testing.T) {
	ctx := context.Background()
	_, inner, s := rig(t)
	require.NoError(t, inner.CreateCase(ctx, storetest.SampleCase("shop", "c1", storetest.T0)))
	_, err := s.GetCase(ctx, "shop", "c1")
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
	_, err = s.ListCases(ctx, "shop", quality.CaseFilter{})
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
}

func TestARowOfAnotherScopeDoesNotOpen(t *testing.T) {
	ctx := context.Background()
	_, inner, s := rig(t)
	a := storetest.SampleCase("shop", "c1", storetest.T0)
	a.Origin.Partition = "p1"
	require.NoError(t, s.CreateCase(ctx, a))
	stored, err := inner.GetCase(ctx, "shop", "c1")
	require.NoError(t, err)
	// the same sealed whole planted in a case that claims another partition
	stored.ID, stored.Origin.Partition = "c2", "p2"
	require.NoError(t, inner.CreateCase(ctx, stored))
	_, err = s.GetCase(ctx, "shop", "c2")
	assert.True(t, domain.HasCode(err, domain.CodeContentScope), "%v", err)
}

func TestAReplayWithoutAnAppIsRefused(t *testing.T) {
	ctx := context.Background()
	_, _, s := rig(t)
	require.NoError(t, s.CreateRun(ctx, storetest.SampleRun("shop", "r1", storetest.T0)))
	rp := storetest.SampleReplay("r1", "c1", "base", storetest.T0)
	rp = rp.PlacedIn("", "")
	err := s.PutReplay(ctx, rp)
	assert.True(t, domain.HasCode(err, domain.CodeContentScopeMismatch), "%v", err)
}

// the tags of the structs and the heads the codec keeps clear say the same
func TestTheTagsAndTheHeadsAgree(t *testing.T) {
	for name, c := range map[string]struct {
		row  any
		head []string
	}{
		"Case":   {quality.Case{}, sealed.CaseHead},
		"Run":    {quality.Run{}, sealed.RunHead},
		"Replay": {quality.Replay{}, sealed.ReplayHead},
		"Grade":  {quality.Grade{}, sealed.GradeHead},
		"Match":  {quality.Match{}, sealed.MatchHead},
	} {
		typ := reflect.TypeOf(c.row)
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			if !f.IsExported() { // the hidden carrier of the sealed whole and of a replay's place
				continue
			}
			j := strings.Split(f.Tag.Get("json"), ",")[0]
			class := f.Tag.Get("content")
			inHead := false
			partial := false
			for _, h := range c.head {
				top, _, nested := strings.Cut(h, ".")
				if top == j {
					inHead, partial = true, nested
				}
			}
			switch class {
			case "clear":
				assert.True(t, inHead && !partial, "%s.%s is tagged clear and is not in the head", name, f.Name)
			case "seal":
				assert.False(t, inHead && !partial, "%s.%s is tagged seal and is in the head", name, f.Name)
			default:
				t.Errorf("%s.%s has class %q", name, f.Name, class)
			}
		}
	}
	_ = time.Time{}
}
