package runtime

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A node re-reads what the database demands of it on every reflection tick
// (docs/2026-12-29-design-migrations.md §6, wave M6). When the database's
// floor has risen past the node's release (a contract step ran while it was
// still up), it drains: the turn in flight ends as a turn does, the resident
// gives its lease back instead of holding it idle, nothing new is claimed,
// and the node says so (Unready, its reflection). It does not exit.
func TestANodeDrainsWhenTheDatabasesFloorRisesAboveIt(t *testing.T) {
	var refusal atomic.Pointer[domain.Error]
	h := newHarnessDeps(t, func(c *Config) { c.ReflectInterval = 2 * time.Second }, func(d *Deps) {
		d.Schema = func(context.Context) domain.NodeSchema {
			s := domain.NodeSchema{Release: "v0.0.1", Stores: []domain.StoreVersion{{Store: "kernel", Found: 2, Wanted: 2}}}
			if e := refusal.Load(); e != nil {
				s.Err = e
			}
			return s
		}
	})
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	recv(t, h.reflections, "first reflection")

	require.NoError(t, h.node.Unready(), "the database is within the floor")
	r := h.fleet()[nodeA]
	require.NotNil(t, r.Schema, "the reflection carries the node's schema")
	assert.Equal(t, "v0.0.1", r.Schema.Release)
	assert.False(t, r.Schema.Draining)

	// a turn is in flight when the floor rises
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.root.ID, reply("hello"))
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")

	refusal.Store(domain.SchemaAheadNeeds("kernel", 3, 2, "v0.0.2"))
	h.clock.Advance(2 * time.Second)
	h.ticks.Fire()
	recv(t, h.reflections, "reflection after the floor rose")

	err := h.node.Unready()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeSchemaAhead), "%v", err)
	r = h.fleet()[nodeA]
	require.NotNil(t, r.Schema)
	assert.True(t, r.Schema.Draining)
	assert.Equal(t, domain.CodeSchemaAhead, r.Schema.Refusal)
	assert.Contains(t, r.Schema.Reason, "v0.0.2")

	// the turn in flight is not cut: it ends final, as any turn does
	close(call.Release)
	end := recv(t, h.turnEnds, "the turn's end")
	assert.True(t, end.Outcome.Final, "a drain lets the turn finish: %+v", end.Outcome)

	// and the resident gives the lease back at once instead of holding it
	recv(t, h.hibernates, "the resident hibernates")
	assert.Equal(t, "", h.agent(f.root.ID).LeaseHolder)
	assert.Equal(t, 0, h.node.Residents())

	// nothing new is claimed, by a notice or by the poll
	h.post(f, "again", h.clock.Now())
	h.node.Kick()
	h.clock.Advance(time.Second)
	h.ticks.Fire()
	assert.Equal(t, "", h.agent(f.root.ID).LeaseHolder, "a draining node claims nothing")
	assert.Equal(t, 0, h.node.Residents())
	select {
	case <-h.beh.started:
		t.Fatal("a draining node began a turn")
	default:
	}
}

// A node whose database is fine is never drained by a check that fails to
// read it: the last answer stands.
func TestASchemaCheckThatCannotReadTheDatabaseDrainsNothing(t *testing.T) {
	var down atomic.Bool
	h := newHarnessDeps(t, func(c *Config) { c.ReflectInterval = 2 * time.Second }, func(d *Deps) {
		d.Schema = func(context.Context) domain.NodeSchema {
			if down.Load() {
				return domain.NodeSchema{Unread: domain.Unavailable("arbor_migration", nil)}
			}
			return domain.NodeSchema{Release: "v0.0.1"}
		}
	})
	h.start()
	recv(t, h.reflections, "first reflection")
	down.Store(true)
	h.clock.Advance(2 * time.Second)
	h.ticks.Fire()
	recv(t, h.reflections, "second reflection")
	require.NoError(t, h.node.Unready())
	r := h.fleet()[nodeA]
	require.NotNil(t, r.Schema)
	assert.Equal(t, "v0.0.1", r.Schema.Release, "the answer before the failure stands")
	assert.False(t, r.Schema.Draining)
}
