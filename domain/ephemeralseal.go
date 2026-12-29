package domain

import (
	"context"
	"strings"
	"time"
)

// What the content codec over the ephemeral store adds to the interface
// (docs/2026-12-26-design-content-encryption.md §10, wave C8): the scope a
// session's content is sealed under, and an append that states it, so the
// per-token delta path asks the session row once per turn and never once per
// token.

// EphemeralSealer is implemented by a sealing EphemeralStore
// (content/ephemeral.Store); a caller that holds a session's scope appends
// through it without a lookup per call, and falls back to AppendStream where
// the store it was given is not one.
type EphemeralSealer interface {
	// SessionScope is the scope session's content is sealed under:
	// ContentScope of its row, read at each call (never cached, §3.3).
	SessionScope(ctx context.Context, session string) (ScopeKey, error)
	// AppendStreamIn is AppendStream sealing under scope, which the caller
	// holds from the session row it read (a turn reads it at its claim):
	// the store does not read the row again. A value sealed under a scope
	// that is not the row's is refused when it is read (the codec checks
	// the row on every read, internal.content_scope).
	AppendStreamIn(ctx context.Context, scope ScopeKey, key Key, id *StreamID, fields map[string]string, opts AppendOpts, now time.Time) (StreamID, error)
}

// IsContentKey is whether the ephemeral key holds a session's content: its
// outbox and delta streams (fields payload and text), its context cache and
// its ctx.kv hash (values). Everything else the store keeps (the fleet's
// health and reflections, node events, telemetry, the series) holds none and
// is never sealed; a key or field name is control.
func IsContentKey(k Key) bool {
	if k.Session == "" {
		return false
	}
	for _, p := range [...]string{"outbox:", "deltas:", "context:", "kv:"} {
		if strings.HasPrefix(k.Name, p) {
			return true
		}
	}
	return false
}
