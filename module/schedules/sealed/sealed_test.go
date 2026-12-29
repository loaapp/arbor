package sealed_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/schedules"
	"github.com/loaapp/arbor/module/schedules/sealed"
	"github.com/loaapp/arbor/module/schedules/store/memory"
)

var t0 = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

const plant = "PLANT-model said: the patient's number is 555-0100"

func fire(t *testing.T, s schedules.Store, session, errText string) {
	fireAs(t, s, "nightly", session, errText)
}

func fireAs(t *testing.T, s schedules.Store, name, session, errText string) {
	t.Helper()
	ctx := context.Background()
	_, err := s.Arm(ctx, "app", name, "every 1h", t0, t0)
	require.NoError(t, err)
	ok, err := s.Claim(ctx, "app", name, t0, "n1", t0.Add(time.Minute), t0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.Record(ctx, "n1", schedules.Firing{App: "app", Name: name, Tick: t0, At: t0, Outcome: domain.ScheduleFailed, Session: session, Error: errText},
		t0.Add(time.Hour), time.Time{}, 10))
}

func TestAnErrorTextIsSealedAtRestAndOpenedOnRead(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Sealer)
	fire(t, s, "s1", plant)

	rawF, err := inner.Firings(ctx, "app", "nightly", 0)
	require.NoError(t, err)
	require.Len(t, rawF, 1)
	assert.NotContains(t, rawF[0].Error, "PLANT")
	assert.True(t, domain.IsSealed(rawF[0].Error))
	assert.Equal(t, domain.ScheduleFailed, rawF[0].Outcome, "the outcome stays clear")
	assert.Equal(t, "s1", rawF[0].Session)
	rawR, err := inner.Runs(ctx, "app")
	require.NoError(t, err)
	require.Len(t, rawR, 1)
	assert.NotContains(t, rawR[0].LastError, "PLANT")

	fs, err := s.Firings(ctx, "app", "nightly", 0)
	require.NoError(t, err)
	assert.Equal(t, plant, fs[0].Error)
	rs, err := s.Runs(ctx, "app")
	require.NoError(t, err)
	assert.Equal(t, plant, rs[0].LastError)
}

func TestAFiringWithNoSessionIsSealedUnderTheApp(t *testing.T) {
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Sealer)
	fireAs(t, s, "none", "", plant)
	fireAs(t, s, "ses", "s1", plant)
	for name, want := range map[string]domain.ScopeKey{"none": domain.AppScope("app"), "ses": domain.PartitionScope("app", "p1")} {
		fs, err := inner.Firings(context.Background(), "app", name, 0)
		require.NoError(t, err)
		p, err := domain.ParseSealed(fs[0].Error)
		require.NoError(t, err)
		assert.Equal(t, want, p.Scope, name)
	}
}

func TestAPlainErrorIsRefused(t *testing.T) {
	ctx := context.Background()
	inner := memory.New()
	s := sealed.Wrap(inner, sealtest.New().Sealer)
	fire(t, inner, "s1", plant)
	_, err := s.Firings(ctx, "app", "nightly", 0)
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
	_, err = s.Runs(ctx, "app")
	assert.True(t, domain.HasCode(err, domain.CodeContentUnsealed), "%v", err)
}

func TestAnErrorOfAnotherScopeDoesNotOpen(t *testing.T) {
	ctx := context.Background()
	rig := sealtest.NewWith(sealtest.Sessions{App: "app", Partition: "p1", Rows: map[string]domain.Session{"s2": {ID: "s2", App: "app", Partition: "p2"}}})
	inner := memory.New()
	s := sealed.Wrap(inner, rig.Sealer)
	fire(t, s, "s1", plant)
	raw, err := inner.Firings(ctx, "app", "nightly", 0)
	require.NoError(t, err)
	// the same sealed text moved under a session of another partition
	require.NoError(t, inner.Record(ctx, "n1", schedules.Firing{App: "app", Name: "nightly", Tick: t0.Add(time.Hour), At: t0, Outcome: domain.ScheduleFailed, Session: "s2", Error: raw[0].Error}, t0.Add(2*time.Hour), time.Time{}, 10))
	_, err = s.Firings(ctx, "app", "nightly", 0)
	assert.True(t, domain.HasCode(err, domain.CodeContentScope), "%v", err)
}

func TestADestroyedKeyMakesErrorsUnreadable(t *testing.T) {
	ctx := context.Background()
	rig := sealtest.New()
	s := sealed.Wrap(memory.New(), rig.Sealer)
	fire(t, s, "s1", plant)
	require.NoError(t, rig.Cipher.Destroy(ctx, domain.PartitionScope("app", "p1")))
	_, err := s.Firings(ctx, "app", "nightly", 0)
	assert.True(t, domain.HasCode(err, "not_found.cipher_key"), "%v", err)
}
