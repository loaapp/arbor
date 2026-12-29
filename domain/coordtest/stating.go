package coordtest

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Stating wraps a store so that every content write states its session and
// content scope, taken from the session row as the runtime and the use
// cases take it from the session they hold (D4). The contract suite builds
// its rows without them (about five hundred call sites that predate the
// scope), and a sealing decorator refuses a write that states none; running
// the suite through Stating over the decorator gives the decorator what the
// production callers give it, with the suite unchanged. A write that states
// a scope of its own is left as it is, so a scenario that states a wrong one
// still sees the refusal.
func Stating(inner domain.CoordinationStore) domain.CoordinationStore {
	return &stating{CoordinationStore: inner}
}

type stating struct{ domain.CoordinationStore }

// unknownOwner is the scope a write states for a session the store does not
// know: the write is refused by the store for what it is (not found, stale),
// and the scope only lets it reach the store's own checks first.
func unknownOwner() domain.ContentOwner { return domain.ContentOwner{App: "unknown"} }

func (s *stating) owner(ctx context.Context, sessionID string) (domain.ContentOwner, error) {
	ses, err := s.CoordinationStore.GetSession(ctx, sessionID)
	if err != nil {
		return unknownOwner(), nil
	}
	return domain.ContentOwnerOf(ses), nil
}

func (s *stating) EnsureRootInstance(ctx context.Context, inst domain.RootInstance, now time.Time) (domain.Agent, bool, error) {
	if inst.Content.IsZero() {
		if o, err := s.owner(ctx, inst.Agent.SessionID); err == nil {
			inst.Content = o
		}
	}
	return s.CoordinationStore.EnsureRootInstance(ctx, inst, now)
}

func (s *stating) JoinParticipant(ctx context.Context, sessionID string, p domain.Participant, max int) (domain.Participant, error) {
	if p.Content.IsZero() {
		if o, err := s.owner(ctx, sessionID); err == nil {
			p.Content = o
		}
	}
	return s.CoordinationStore.JoinParticipant(ctx, sessionID, p, max)
}

func (s *stating) InsertMessage(ctx context.Context, m domain.Message, now time.Time) (int64, bool, error) {
	if m.Content.IsZero() {
		if o, err := s.owner(ctx, m.SessionID); err == nil {
			m.Content = o
		}
	}
	return s.CoordinationStore.InsertMessage(ctx, m, now)
}

func (s *stating) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	if c.SessionID == "" || c.Content.IsZero() {
		a, err := s.CoordinationStore.GetAgent(ctx, c.AgentID)
		if err == nil && c.SessionID == "" {
			c.SessionID = a.SessionID
		} else if c.SessionID == "" {
			c.SessionID = "unknown"
		}
		if c.Content.IsZero() {
			c.Content = unknownOwner()
			if err == nil {
				c.Content, _ = s.owner(ctx, a.SessionID)
			}
		}
	}
	return s.CoordinationStore.CommitStep(ctx, c, now)
}

func (s *stating) AppendEvents(ctx context.Context, sessionID string, events []domain.LedgerEvent, now time.Time) error {
	if o, err := s.owner(ctx, sessionID); err == nil {
		events = append([]domain.LedgerEvent(nil), events...)
		for i := range events {
			if events[i].Content.IsZero() {
				events[i].Content = o
			}
		}
	}
	return s.CoordinationStore.AppendEvents(ctx, sessionID, events, now)
}

func (s *stating) ForkSession(ctx context.Context, cmd domain.ForkCmd, now time.Time) (domain.Session, error) {
	if cmd.Content.IsZero() {
		if o, err := s.owner(ctx, cmd.From); err == nil {
			cmd.Content = o
		}
	}
	return s.CoordinationStore.ForkSession(ctx, cmd, now)
}

func (s *stating) ImportSession(ctx context.Context, cmd domain.ImportCmd, now time.Time) (domain.Session, error) {
	if cmd.Content.IsZero() {
		cmd.Content = domain.ImportContentOwner(cmd)
	}
	return s.CoordinationStore.ImportSession(ctx, cmd, now)
}
