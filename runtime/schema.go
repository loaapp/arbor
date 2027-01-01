package runtime

import (
	"context"
	"log/slog"

	"github.com/loaapp/arbor/domain"
)

// The node's schema check and its drain (docs/2026-12-29-design-migrations.md
// §6). At each reflection tick the node asks Deps.Schema what the database
// demands of it. A database whose floor has risen above the node's release
// (a contract migration ran while the node was up: `migrate` refuses that
// while a node of the older release is registered, so this is a node its
// list did not have, or a run made by hand) drains the node:
//
//   - a turn in flight is not cut: a step is atomic and a turn ends as it
//     would have (the drain is no shutdown, which cancels turns);
//   - a resident that has finished its turn gives its lease back at once,
//     instead of holding it idle or asking for another turn;
//   - no notice and no poll claims anything;
//   - Unready answers the refusal (conflict.schema_ahead), which /healthz
//     shows, and the reflection carries it.
//
// The drain is one way: a floor never falls, and the node does not exit by
// itself; an operator replaces it with the release the refusal names. A check
// that could not read the database changes nothing.

// checkSchema runs Deps.Schema and keeps its answer for the reflection.
func (n *Node) checkSchema(ctx context.Context) {
	if n.d.Schema == nil {
		return
	}
	s := n.d.Schema(ctx)
	if s.Unread != nil {
		n.d.Logger.DebugContext(ctx, "schema check could not read the database", slog.Any("error", s.Unread))
		return
	}
	if s.Err != nil {
		s.Draining = true
		if de := domain.As(s.Err); de != nil {
			s.Refusal, s.Reason = de.Code, de.Reason
		} else {
			s.Refusal, s.Reason = domain.CodeSchemaAhead, s.Err.Error()
		}
		n.drain(ctx, s.Err)
	}
	n.mu.Lock()
	n.schema = s
	n.mu.Unlock()
}

// schemaShown is the last schema answer, for the reflection; nil before the
// first one (and for a node with no check).
func (n *Node) schemaShown() *domain.NodeSchema {
	if n.d.Schema == nil {
		return nil
	}
	s := n.schema
	return &s
}

// drain stops the node taking work, once.
func (n *Node) drain(ctx context.Context, err error) {
	n.drainOnce.Do(func() {
		n.mu.Lock()
		n.drainErr = err
		n.mu.Unlock()
		close(n.draining)
		n.d.Logger.ErrorContext(ctx, "the database's floor is above this node: draining, no new work is taken", slog.Any("error", err))
		// a resident holding its lease idle leaves now, not at its hold's end
		n.wakeResidents(domain.WakeCauseAsked)
	})
}

// isDraining reports whether the drain began.
func (n *Node) isDraining() bool {
	select {
	case <-n.draining:
		return true
	default:
		return false
	}
}

// Unready is nil for a node that takes work, and the refusal (a
// conflict.schema_ahead naming the release to run) for one that is draining:
// the edge's /healthz answers it.
func (n *Node) Unready() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.drainErr
}
