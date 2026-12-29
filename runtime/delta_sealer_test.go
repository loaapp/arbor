package runtime

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// sealingStreams is an ephemeral store that states itself a
// domain.EphemeralSealer (the content codec's shape), counting how the
// delta sink reaches it.
type sealingStreams struct {
	domain.EphemeralStore
	scopes atomic.Int64
	scoped atomic.Int64
	plain  atomic.Int64
}

func (s *sealingStreams) SessionScope(context.Context, string) (domain.ScopeKey, error) {
	s.scopes.Add(1)
	return domain.PartitionScope("app", "p1"), nil
}

func (s *sealingStreams) AppendStreamIn(ctx context.Context, scope domain.ScopeKey, key domain.Key, id *domain.StreamID, f map[string]string, o domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	if scope == domain.PartitionScope("app", "p1") {
		s.scoped.Add(1)
	}
	return s.EphemeralStore.AppendStream(ctx, key, id, f, o, now)
}

func (s *sealingStreams) AppendStream(ctx context.Context, key domain.Key, id *domain.StreamID, f map[string]string, o domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	if key.Name[:7] == "deltas:" {
		s.plain.Add(1)
	}
	return s.EphemeralStore.AppendStream(ctx, key, id, f, o, now)
}

// A turn's token fragments go to a sealing store with the session's scope
// asked once for the turn, not once per token (the content codec's hot path,
// docs/2026-12-26-design-content-encryption.md §10).
func TestADeltaSinkAsksTheSealingStoreForTheScopeOncePerTurn(t *testing.T) {
	var streams *sealingStreams
	h := newHarnessDeps(t, nil, func(d *Deps) {
		streams = &sealingStreams{EphemeralStore: d.Streams.(*memory.EphemeralStore)}
		d.Streams = streams
	})
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, _ int) error {
			for _, tok := range []string{"a", "b", "c", "d", "e"} {
				tc.Deltas.Delta(ctx, tok)
			}
			tc.Deltas.ToolProgress(ctx, domain.ToolProgress{CallID: "c1", Tool: "search", Text: "working"})
			return nil
		}
	})
	h.post(f, "now", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	require.Len(t, h.stream(domain.DeltaStreamKey(f.session.ID, f.root.ID)), 6)
	assert.Equal(t, int64(1), streams.scopes.Load(), "the session's scope is read once for six fragments")
	assert.Equal(t, int64(6), streams.scoped.Load(), "every fragment is appended under it")
	assert.Zero(t, streams.plain.Load(), "none takes the path that reads the row each time")
}
