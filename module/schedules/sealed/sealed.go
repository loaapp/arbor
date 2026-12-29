// Package sealed is the content codec over the schedules module's store
// (docs/2026-12-26-design-content-encryption.md §9, wave C7): the error
// text of a firing and of a run's last firing (a failure's reason can copy
// what a session or a model said) is sealed; the schedule's name, spec,
// ticks, outcome, session id, attempts and leases are control and stay
// clear. A firing is sealed under the scope of the session it reached or
// opened, else under its app's: the schedule keeps no partition of its own
// (the environment's settings name it), and an error that names no session
// is the module's own text.
//
// It imports domain and the module only; the root wires it over the store
// it opens, where the node seals.
package sealed

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/schedules"
)

// ClassError is the class an error text is sealed under.
const ClassError = schedules.ClassError

// Store is a schedules.Store whose error texts pass through a codec.
// Embedding forwards every method that carries none.
type Store struct {
	schedules.Store
	m domain.ModuleSealer
}

var _ schedules.Store = (*Store)(nil)

// Wrap puts the codec over inner.
func Wrap(inner schedules.Store, m domain.ModuleSealer) *Store { return &Store{Store: inner, m: m} }

// Unwrap is the store the codec sits over.
func (s *Store) Unwrap() schedules.Store { return s.Store }

func (s *Store) scope(ctx context.Context, app, session string) (domain.ScopeKey, error) {
	return s.m.RowScope(ctx, app, "", session)
}

func (s *Store) openRun(ctx context.Context, r schedules.Run) (schedules.Run, error) {
	if r.LastError == "" {
		return r, nil
	}
	scope, err := s.scope(ctx, r.App, r.LastSession)
	if err != nil {
		return schedules.Run{}, err
	}
	r.LastError, err = s.m.Open(ctx, scope, ClassError, r.LastError)
	return r, err
}

func (s *Store) openFiring(ctx context.Context, f schedules.Firing) (schedules.Firing, error) {
	if f.Error == "" {
		return f, nil
	}
	scope, err := s.scope(ctx, f.App, f.Session)
	if err != nil {
		return schedules.Firing{}, err
	}
	f.Error, err = s.m.Open(ctx, scope, ClassError, f.Error)
	return f, err
}

// Arm opens the run it returns.
func (s *Store) Arm(ctx context.Context, app, name, spec string, next, now time.Time) (schedules.Run, error) {
	r, err := s.Store.Arm(ctx, app, name, spec, next, now)
	if err != nil {
		return r, err
	}
	return s.openRun(ctx, r)
}

// Runs opens every run listed.
func (s *Store) Runs(ctx context.Context, app string) ([]schedules.Run, error) {
	rs, err := s.Store.Runs(ctx, app)
	if err != nil {
		return nil, err
	}
	for i := range rs {
		if rs[i], err = s.openRun(ctx, rs[i]); err != nil {
			return nil, err
		}
	}
	return rs, nil
}

// Record seals the firing's error text.
func (s *Store) Record(ctx context.Context, node string, f schedules.Firing, next, retry time.Time, keep int) error {
	if f.Error != "" {
		scope, err := s.scope(ctx, f.App, f.Session)
		if err != nil {
			return err
		}
		if f.Error, err = s.m.Seal(ctx, scope, ClassError, f.Error); err != nil {
			return err
		}
	}
	return s.Store.Record(ctx, node, f, next, retry, keep)
}

// Firings opens the log.
func (s *Store) Firings(ctx context.Context, app, name string, limit int) ([]schedules.Firing, error) {
	fs, err := s.Store.Firings(ctx, app, name, limit)
	if err != nil {
		return nil, err
	}
	for i := range fs {
		if fs[i], err = s.openFiring(ctx, fs[i]); err != nil {
			return nil, err
		}
	}
	return fs, nil
}
