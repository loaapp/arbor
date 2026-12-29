package memory_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/piitest"
	mem "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/memory/sealed"
	"github.com/loaapp/arbor/module/memory/store/memory"
	"github.com/loaapp/arbor/module/memory/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(*testing.T) mem.Store { return memory.New() })
}

// the same contract, through the content codec: a note's text is sealed
// under its scope and every behaviour the contract names is unchanged
func TestContractSealed(t *testing.T) {
	storetest.Run(t, func(*testing.T) mem.Store { return sealed.Wrap(memory.New(), sealtest.New().Sealer) })
}

// a flagged note key through the codec (storetest.RunPII)
func TestFlaggedKeys(t *testing.T) {
	storetest.RunPII(t, func(*testing.T) storetest.PIIStores {
		raw := memory.New()
		return storetest.PIIStores{Sealed: sealed.Wrap(raw, sealtest.New().Sealer).WithPIIDetector(piitest.NewMemory()), Raw: raw}
	})
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(*testing.T) (mem.Store, func()) {
		s := memory.New()
		return s, func() { s.Unavailable(true) }
	})
}

func TestFaults(t *testing.T) {
	ctx := context.Background()
	ref := mem.Ref{App: "app", Session: "s1", Among: mem.AmongActor, Owner: "a1", Key: "k"}
	c := mem.Call{App: "app", Session: "s1", By: "a1", ID: "c1", At: storetest.T0}

	t.Run("down, then up", func(t *testing.T) {
		s := memory.New()
		s.Unavailable(true)
		_, err := s.Put(ctx, mem.Write{Ref: ref, Text: "x", Call: c})
		assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
		_, err = s.List(ctx, mem.Filter{App: "app", Sessions: []string{"s1"}})
		assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
		s.Unavailable(false)
		r, err := s.Put(ctx, mem.Write{Ref: ref, Text: "x", Call: c})
		require.NoError(t, err)
		assert.Equal(t, int64(1), r.Version, "the refused write recorded no call")
	})

	t.Run("one call fails", func(t *testing.T) {
		s := memory.New()
		s.FailNext(memory.OpPut, 1)
		_, err := s.Put(ctx, mem.Write{Ref: ref, Text: "x", Call: c})
		assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
		_, ok, err := s.Get(ctx, ref)
		require.NoError(t, err, "other operations still work")
		assert.False(t, ok)
		r, err := s.Put(ctx, mem.Write{Ref: ref, Text: "x", Call: c})
		require.NoError(t, err, "the next one works")
		assert.Equal(t, int64(1), r.Version)
	})
}
