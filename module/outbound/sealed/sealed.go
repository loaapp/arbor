// Package sealed is the content codec over the outbound module's store
// (docs/2026-12-26-design-content-encryption.md §14, A.5, wave C7).
//
// Sealed: the cursor's target literals (the URL, the credential and the
// header values of a run-time target, which are credentials) under the
// session's content scope; the cursor's last error and the attempt log's
// error texts (a receiver's words) under the app's scope, since the
// cross-session dead-letter summary (Store.DeadLetters) knows an app and no
// session. Clear: the cursor's names, positions, counters, leases, the
// target's kind, auth mode, event types and timeout, and an attempt's
// status.
//
// The brief moves the target to the secret plane; this module may not
// import it and the minting design is its own work, so the target is sealed
// where it stands (a departure the PR names).
//
// It imports domain and the module.
package sealed

import (
	"context"
	"encoding/json"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/outbound"
)

// The classes the columns are sealed under.
const (
	ClassTarget = outbound.ClassTarget
	ClassError  = outbound.ClassError
)

// Store is an outbound.Store whose text passes through a codec.
type Store struct {
	outbound.Store
	m domain.ModuleSealer
}

var _ outbound.Store = (*Store)(nil)

// Wrap puts the codec over inner.
func Wrap(inner outbound.Store, m domain.ModuleSealer) *Store { return &Store{Store: inner, m: m} }

// Unwrap is the store the codec sits over.
func (s *Store) Unwrap() outbound.Store { return s.Store }

// literals is what of a target is sealed: carried in the target's URL as
// one sealed text, so the stored shape is the target's own.
type literals struct {
	URL        string            `json:"u,omitempty"`
	Credential string            `json:"c,omitempty"`
	Headers    map[string]string `json:"h,omitempty"`
}

func (s *Store) sealTarget(ctx context.Context, session string, t domain.OutboundTarget) (domain.OutboundTarget, error) {
	if t.URL == "" && t.Credential == "" && len(t.Headers) == 0 {
		return t, nil
	}
	scope, err := s.m.SessionScope(ctx, session)
	if err != nil {
		return t, err
	}
	b, err := json.Marshal(literals{URL: t.URL, Credential: t.Credential, Headers: t.Headers})
	if err != nil {
		return t, err
	}
	sealed, err := s.m.Seal(ctx, scope, ClassTarget, string(b))
	if err != nil {
		return t, err
	}
	t.URL, t.Credential, t.Headers = sealed, "", nil
	return t, nil
}

func (s *Store) openTarget(ctx context.Context, session string, t domain.OutboundTarget) (domain.OutboundTarget, error) {
	if t.URL == "" && t.Credential == "" && len(t.Headers) == 0 {
		return t, nil
	}
	scope, err := s.m.SessionScope(ctx, session)
	if err != nil {
		return t, err
	}
	plain, err := s.m.Open(ctx, scope, ClassTarget, t.URL)
	if err != nil {
		return t, err
	}
	var l literals
	if err := json.Unmarshal([]byte(plain), &l); err != nil {
		return t, domain.New(domain.CodeContentFormat, "a sealed outbound target does not hold its literals")
	}
	t.URL, t.Credential, t.Headers = l.URL, l.Credential, l.Headers
	return t, nil
}

func (s *Store) Open(ctx context.Context, c outbound.Cursor) error {
	var err error
	if c.Target, err = s.sealTarget(ctx, c.Session, c.Target); err != nil {
		return err
	}
	if c.LastError != "" {
		if c.LastError, err = s.m.Seal(ctx, domain.AppScope(c.App), ClassError, c.LastError); err != nil {
			return err
		}
	}
	return s.Store.Open(ctx, c)
}

func (s *Store) openCursors(ctx context.Context, cs []outbound.Cursor, err error) ([]outbound.Cursor, error) {
	if err != nil {
		return cs, err
	}
	for i, c := range cs {
		if cs[i].Target, err = s.openTarget(ctx, c.Session, c.Target); err != nil {
			return nil, err
		}
		if cs[i].LastError, err = s.m.Open(ctx, domain.AppScope(c.App), ClassError, c.LastError); err != nil {
			return nil, err
		}
	}
	return cs, nil
}

func (s *Store) Cursors(ctx context.Context, q outbound.CursorQuery) ([]outbound.Cursor, error) {
	cs, err := s.Store.Cursors(ctx, q)
	return s.openCursors(ctx, cs, err)
}

// appOf is the app of the session's cursor for ingress: the scope an error
// text of it is sealed under.
func (s *Store) appOf(ctx context.Context, session, ingress string) (string, error) {
	cs, err := s.Store.Cursors(ctx, outbound.CursorQuery{Session: session})
	if err != nil {
		return "", err
	}
	for _, c := range cs {
		if c.Ingress == ingress {
			return c.App, nil
		}
	}
	return "", outbound.CursorNotFound(session, ingress)
}

// Fail seals the attempt's error under the cursor's app.
func (s *Store) Fail(ctx context.Context, a outbound.Attempt, next time.Time) error {
	if a.Error != "" {
		app, err := s.appOf(ctx, a.Session, a.Ingress)
		if err != nil {
			return err
		}
		if a.Error, err = s.m.Seal(ctx, domain.AppScope(app), ClassError, a.Error); err != nil {
			return err
		}
	}
	return s.Store.Fail(ctx, a, next)
}

func (s *Store) Attempts(ctx context.Context, session string, limit int) ([]outbound.Attempt, error) {
	as, err := s.Store.Attempts(ctx, session, limit)
	if err != nil || len(as) == 0 {
		return as, err
	}
	cs, err := s.Store.Cursors(ctx, outbound.CursorQuery{Session: session})
	if err != nil {
		return nil, err
	}
	apps := map[string]string{}
	for _, c := range cs {
		apps[c.Ingress] = c.App
	}
	for i, a := range as {
		if a.Error == "" {
			continue
		}
		app, ok := apps[a.Ingress]
		if !ok {
			return nil, outbound.CursorNotFound(session, a.Ingress)
		}
		if as[i].Error, err = s.m.Open(ctx, domain.AppScope(app), ClassError, a.Error); err != nil {
			return nil, err
		}
	}
	return as, nil
}

func (s *Store) DeadLetters(ctx context.Context, since time.Time) ([]outbound.DeadLetterGroup, error) {
	gs, err := s.Store.DeadLetters(ctx, since)
	if err != nil {
		return nil, err
	}
	for i, g := range gs {
		if gs[i].LastError, err = s.m.Open(ctx, domain.AppScope(g.App), ClassError, g.LastError); err != nil {
			return nil, err
		}
	}
	return gs, nil
}
