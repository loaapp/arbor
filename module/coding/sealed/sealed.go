// Package sealed is the content codec over the coding module's store
// (docs/2026-12-26-design-content-encryption.md §9, A.5, wave C7). What the
// module keeps as text a person or a host wrote is sealed: a workspace's
// host reason and save cause, the cause of an owed destroy, the outcome a
// call came to, and a held wait's pattern. An approval's key (which can be
// made from a command's text) is kept as a keyed digest: the text is never
// stored. Every other column is control or an operational name and stays
// clear (a repository's URL and a branch are operational, §A.5).
//
// One rule places a row: the content scope of its session (the session's
// row, read at each call and never cached), which for a session in a
// partition is the partition's scope, the one the module's blob home
// (coding.Home(app, partition)) is sealed under, so a partition's erase
// destroys the key of both. A digest is a function of the scope, so a key
// is matched only inside one session's scope.
//
// It imports domain, the module and its host package.
package sealed

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/host"
)

// The classes the columns are sealed under.
const (
	ClassHostReason = "coding.host_reason"
	ClassSaveCause  = "coding.host_save_cause"
	ClassOwedCause  = "coding.owed_cause"
	ClassOutcome    = "coding.call_outcome"
	ClassPattern    = "coding.wait_pattern"
)

// Store is a coding.Store whose text passes through a codec. Embedding
// forwards every method that carries none of it.
type Store struct {
	coding.Store
	m domain.ModuleSealer
}

var _ coding.Store = (*Store)(nil)

// Wrap puts the codec over inner.
func Wrap(inner coding.Store, m domain.ModuleSealer) *Store { return &Store{Store: inner, m: m} }

// Unwrap is the store the codec sits over.
func (s *Store) Unwrap() coding.Store { return s.Store }

// scope is the content scope of a session's rows. A row that names no
// session has no scope: a sealed node refuses it.
// bound is a cause as the stores keep it: cut to coding.MaxSaveCause, before
// it is sealed (a sealed text cut by a store would not open).
func bound(c string) string {
	if len(c) > coding.MaxSaveCause {
		return c[:coding.MaxSaveCause]
	}
	return c
}

// isOutcome says an outcome is one of the fixed words (coding.CallAnswered,
// coding.CallRefused) or none: control vocabulary that holds no text.
func isOutcome(o string) bool {
	return o == "" || o == coding.CallAnswered || o == coding.CallRefused
}

func (s *Store) scope(ctx context.Context, session string) (domain.ScopeKey, error) {
	if session == "" {
		return "", domain.New(domain.CodeContentScopeMismatch, "a coding row that holds content names no session, so it cannot be placed under a key").WithRetryable(false)
	}
	return s.m.SessionScope(ctx, session)
}

func (s *Store) sealWS(ctx context.Context, w coding.Workspace) (coding.Workspace, error) {
	if w.Host.Reason == "" && w.Host.SaveCause == "" {
		return w, nil
	}
	scope, err := s.scope(ctx, w.Session)
	if err != nil {
		return w, err
	}
	if w.Host.Reason, err = s.m.Seal(ctx, scope, ClassHostReason, w.Host.Reason); err != nil {
		return w, err
	}
	w.Host.SaveCause, err = s.m.Seal(ctx, scope, ClassSaveCause, bound(w.Host.SaveCause))
	return w, err
}

func (s *Store) openWS(ctx context.Context, w coding.Workspace) (coding.Workspace, error) {
	if w.Host.Reason == "" && w.Host.SaveCause == "" {
		return w, nil
	}
	scope, err := s.scope(ctx, w.Session)
	if err != nil {
		return w, err
	}
	if w.Host.Reason, err = s.m.Open(ctx, scope, ClassHostReason, w.Host.Reason); err != nil {
		return w, err
	}
	w.Host.SaveCause, err = s.m.Open(ctx, scope, ClassSaveCause, w.Host.SaveCause)
	return w, err
}

func (s *Store) openWSs(ctx context.Context, ws []coding.Workspace, err error) ([]coding.Workspace, error) {
	if err != nil {
		return ws, err
	}
	for i := range ws {
		if ws[i], err = s.openWS(ctx, ws[i]); err != nil {
			return nil, err
		}
	}
	return ws, nil
}

// Create seals the row's host texts and opens the row it answers.
func (s *Store) Create(ctx context.Context, w coding.Workspace) (coding.Workspace, bool, error) {
	w, err := s.sealWS(ctx, w)
	if err != nil {
		return coding.Workspace{}, false, err
	}
	got, created, err := s.Store.Create(ctx, w)
	if err != nil {
		return got, created, err
	}
	got, err = s.openWS(ctx, got)
	return got, created, err
}

func (s *Store) Get(ctx context.Context, actor string) (coding.Workspace, error) {
	w, err := s.Store.Get(ctx, actor)
	if err != nil {
		return w, err
	}
	return s.openWS(ctx, w)
}

func (s *Store) List(ctx context.Context, session string) ([]coding.Workspace, error) {
	ws, err := s.Store.List(ctx, session)
	return s.openWSs(ctx, ws, err)
}

func (s *Store) Materialize(ctx context.Context, actor string, p coding.Placed) (coding.Workspace, error) {
	w, err := s.Store.Materialize(ctx, actor, p)
	if err != nil {
		return w, err
	}
	return s.openWS(ctx, w)
}

func (s *Store) Closed(ctx context.Context, before time.Time, limit int) ([]coding.Workspace, error) {
	ws, err := s.Store.Closed(ctx, before, limit)
	return s.openWSs(ctx, ws, err)
}

func (s *Store) Held(ctx context.Context, node string) ([]coding.Workspace, error) {
	ws, err := s.Store.Held(ctx, node)
	return s.openWSs(ctx, ws, err)
}

func (s *Store) Hosts(ctx context.Context, states []coding.HostState, node string, now time.Time, limit int) ([]coding.Workspace, error) {
	ws, err := s.Store.Hosts(ctx, states, node, now, limit)
	return s.openWSs(ctx, ws, err)
}

// SetHost seals the new host's texts under the row's session.
func (s *Store) SetHost(ctx context.Context, actor string, version int, to coding.HostPlacement) (coding.Workspace, bool, error) {
	if to.Reason != "" || to.SaveCause != "" {
		row, err := s.Store.Get(ctx, actor)
		if err != nil {
			return coding.Workspace{}, false, err
		}
		scope, err := s.scope(ctx, row.Session)
		if err != nil {
			return coding.Workspace{}, false, err
		}
		if to.Reason, err = s.m.Seal(ctx, scope, ClassHostReason, to.Reason); err != nil {
			return coding.Workspace{}, false, err
		}
		if to.SaveCause, err = s.m.Seal(ctx, scope, ClassSaveCause, bound(to.SaveCause)); err != nil {
			return coding.Workspace{}, false, err
		}
	}
	w, swapped, err := s.Store.SetHost(ctx, actor, version, to)
	if err != nil {
		return w, swapped, err
	}
	w, err = s.openWS(ctx, w)
	return w, swapped, err
}

func (s *Store) Delete(ctx context.Context, actor string) (coding.Workspace, bool, error) {
	w, found, err := s.Store.Delete(ctx, actor)
	if err != nil || !found {
		return w, found, err
	}
	w, err = s.openWS(ctx, w)
	return w, found, err
}

func (s *Store) DeleteSession(ctx context.Context, session string) ([]coding.Workspace, error) {
	ws, err := s.Store.DeleteSession(ctx, session)
	return s.openWSs(ctx, ws, err)
}

// ---- approvals ----

// RememberApproval keeps the approval under the keyed digest of key.
func (s *Store) RememberApproval(ctx context.Context, session, key, by string, at time.Time) error {
	scope, err := s.scope(ctx, session)
	if err != nil {
		return err
	}
	d, err := s.m.Digest(ctx, scope, key)
	if err != nil {
		return err
	}
	return s.Store.RememberApproval(ctx, session, d, by, at)
}

func (s *Store) Approval(ctx context.Context, session, key string) (string, bool, error) {
	scope, err := s.scope(ctx, session)
	if err != nil {
		return "", false, err
	}
	d, err := s.m.Digest(ctx, scope, key)
	if err != nil {
		return "", false, err
	}
	return s.Store.Approval(ctx, session, d)
}

// ---- calls ----

func (s *Store) RecordCall(ctx context.Context, r coding.CallRecord) (coding.CallRecord, bool, error) {
	if isOutcome(r.Outcome) {
		kept, mine, err := s.Store.RecordCall(ctx, r)
		if err == nil && !isOutcome(kept.Outcome) {
			var scope domain.ScopeKey
			if scope, err = s.scope(ctx, kept.Session); err == nil {
				kept.Outcome, err = s.m.Open(ctx, scope, ClassOutcome, kept.Outcome)
			}
		}
		return kept, mine, err
	}
	scope, err := s.scope(ctx, r.Session)
	if err != nil {
		return coding.CallRecord{}, false, err
	}
	if r.Outcome, err = s.m.Seal(ctx, scope, ClassOutcome, r.Outcome); err != nil {
		return coding.CallRecord{}, false, err
	}
	kept, mine, err := s.Store.RecordCall(ctx, r)
	if err != nil {
		return kept, mine, err
	}
	if !isOutcome(kept.Outcome) {
		if kept.Outcome, err = s.m.Open(ctx, scope, ClassOutcome, kept.Outcome); err != nil {
			return coding.CallRecord{}, false, err
		}
	}
	return kept, mine, nil
}

// EndCall: an outcome is one of the fixed words and kept as it is; any
// other text is sealed under the session of the actor's row.
func (s *Store) EndCall(ctx context.Context, actor, callID, holder, outcome string) error {
	if !isOutcome(outcome) {
		row, err := s.Store.Get(ctx, actor)
		if err != nil {
			return err
		}
		scope, err := s.scope(ctx, row.Session)
		if err != nil {
			return err
		}
		if outcome, err = s.m.Seal(ctx, scope, ClassOutcome, outcome); err != nil {
			return err
		}
	}
	return s.Store.EndCall(ctx, actor, callID, holder, outcome)
}

// ---- owed destroys ----

func (s *Store) OweDestroy(ctx context.Context, o coding.OwedDestroy) error {
	if o.Cause != "" {
		scope, err := s.scope(ctx, o.Session)
		if err != nil {
			return err
		}
		if o.Cause, err = s.m.Seal(ctx, scope, ClassOwedCause, bound(o.Cause)); err != nil {
			return err
		}
	}
	return s.Store.OweDestroy(ctx, o)
}

func (s *Store) openOwed(ctx context.Context, os []coding.OwedDestroy, err error) ([]coding.OwedDestroy, error) {
	if err != nil {
		return os, err
	}
	for i := range os {
		if os[i].Cause == "" {
			continue
		}
		scope, err := s.scope(ctx, os[i].Session)
		if err != nil {
			return nil, err
		}
		if os[i].Cause, err = s.m.Open(ctx, scope, ClassOwedCause, os[i].Cause); err != nil {
			return nil, err
		}
	}
	return os, nil
}

func (s *Store) DueDestroys(ctx context.Context, now time.Time, limit int) ([]coding.OwedDestroy, error) {
	os, err := s.Store.DueDestroys(ctx, now, limit)
	return s.openOwed(ctx, os, err)
}

func (s *Store) OwedDestroys(ctx context.Context) ([]coding.OwedDestroy, error) {
	os, err := s.Store.OwedDestroys(ctx)
	return s.openOwed(ctx, os, err)
}

// DestroyAttempted seals the cause under the session of the debt it names.
func (s *Store) DestroyAttempted(ctx context.Context, backend, handle string, next time.Time, cause string) error {
	if cause != "" {
		debts, err := s.Store.OwedDestroys(ctx)
		if err != nil {
			return err
		}
		found := false
		for _, d := range debts {
			if d.Backend != backend || d.Handle != handle {
				continue
			}
			scope, err := s.scope(ctx, d.Session)
			if err != nil {
				return err
			}
			if cause, err = s.m.Seal(ctx, scope, ClassOwedCause, bound(cause)); err != nil {
				return err
			}
			found = true
			break
		}
		if !found { // no debt: the store changes nothing, and nothing is kept
			cause = ""
		}
	}
	return s.Store.DestroyAttempted(ctx, backend, handle, next, cause)
}

// ---- held waits ----

func (s *Store) AddWait(ctx context.Context, w host.Wait) error {
	if w.Pattern != "" {
		scope, err := s.scope(ctx, w.Session)
		if err != nil {
			return err
		}
		if w.Pattern, err = s.m.Seal(ctx, scope, ClassPattern, w.Pattern); err != nil {
			return err
		}
	}
	return s.Store.AddWait(ctx, w)
}

func (s *Store) openWaits(ctx context.Context, ws []host.Wait, err error) ([]host.Wait, error) {
	if err != nil {
		return ws, err
	}
	for i := range ws {
		if ws[i].Pattern == "" {
			continue
		}
		scope, err := s.scope(ctx, ws[i].Session)
		if err != nil {
			return nil, err
		}
		if ws[i].Pattern, err = s.m.Open(ctx, scope, ClassPattern, ws[i].Pattern); err != nil {
			return nil, err
		}
	}
	return ws, nil
}

func (s *Store) ListWaits(ctx context.Context, actor string) ([]host.Wait, error) {
	ws, err := s.Store.ListWaits(ctx, actor)
	return s.openWaits(ctx, ws, err)
}

func (s *Store) DueWaits(ctx context.Context, now time.Time) ([]host.Wait, error) {
	ws, err := s.Store.DueWaits(ctx, now)
	return s.openWaits(ctx, ws, err)
}
