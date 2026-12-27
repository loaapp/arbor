// Package kernel is the content codec over the kernel's store
// (docs/2026-12-26-design-content-encryption.md §9, wave C2): a stateless
// decorator in the shape of store/routed that will seal what the kernel's
// content columns hold and open it again. In C2 it is the skeleton and
// seals nothing: every call is forwarded as it came, the write paths that
// carry content (the eight Appendix C marks in or both) each have their own
// method where C3 puts the seal, and a test runs the whole contract suite
// through it so a later change cannot break a store behind it silently.
//
// It imports domain only. The root wires it over the store it opens and is
// the one place that names a concrete store.
package kernel

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Store is a domain.CoordinationStore whose content passes through a codec.
// Embedding forwards every method the codec has nothing to say about (the
// control ones, Appendix C's ctl); the methods content crosses are written
// out below.
type Store struct {
	domain.CoordinationStore
}

var _ domain.CoordinationStore = (*Store)(nil)

// Wrap puts the content codec over inner. The codec is the identity until
// C3: nothing is sealed, and a value read is the value stored.
func Wrap(inner domain.CoordinationStore) *Store { return &Store{CoordinationStore: inner} }

// Unwrap is the store the codec sits over.
func (s *Store) Unwrap() domain.CoordinationStore { return s.CoordinationStore }

// ---- the writes content crosses into (Appendix C: in, both) ---------------

// CreateSession forwards: C3 seals the params, the participants' names, the
// roots' state and projection and the boots' payloads under the session's
// scope.
func (s *Store) CreateSession(ctx context.Context, ses domain.Session, roots []domain.Agent, boots []domain.Message, bindings []domain.Binding) error {
	return s.CoordinationStore.CreateSession(ctx, ses, roots, boots, bindings)
}

// ForkSession forwards: C4 rewrites the origin's ids in what it copies.
func (s *Store) ForkSession(ctx context.Context, cmd domain.ForkCmd, now time.Time) (domain.Session, error) {
	return s.CoordinationStore.ForkSession(ctx, cmd, now)
}

// ImportSession forwards: C4 seals the archive's rows under the importing
// session's scope.
func (s *Store) ImportSession(ctx context.Context, cmd domain.ImportCmd, now time.Time) (domain.Session, error) {
	return s.CoordinationStore.ImportSession(ctx, cmd, now)
}

// EnsureRootInstance forwards: C3 seals the instance's state and boot.
func (s *Store) EnsureRootInstance(ctx context.Context, inst domain.RootInstance, now time.Time) (domain.Agent, bool, error) {
	return s.CoordinationStore.EnsureRootInstance(ctx, inst, now)
}

// JoinParticipant forwards: C3 seals the participant's name.
func (s *Store) JoinParticipant(ctx context.Context, sessionID string, p domain.Participant, max int) (domain.Participant, error) {
	return s.CoordinationStore.JoinParticipant(ctx, sessionID, p, max)
}

// InsertMessage forwards: C3 seals the message's payload.
func (s *Store) InsertMessage(ctx context.Context, m domain.Message, now time.Time) (int64, bool, error) {
	return s.CoordinationStore.InsertMessage(ctx, m, now)
}

// CommitStep forwards: C3 seals the step's entries, state, projection, send
// bodies and notes under the scope the commit states.
func (s *Store) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	return s.CoordinationStore.CommitStep(ctx, c, now)
}

// AppendEvents forwards: C3 seals the events' payloads.
func (s *Store) AppendEvents(ctx context.Context, sessionID string, events []domain.LedgerEvent, now time.Time) error {
	return s.CoordinationStore.AppendEvents(ctx, sessionID, events, now)
}
