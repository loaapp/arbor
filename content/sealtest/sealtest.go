// Package sealtest is what the tests of the modules' sealed stores share
// (docs/2026-12-26-design-content-encryption.md §9, wave C7): a
// domain.ModuleSealer over the built-in content cipher and the fake key
// source, and sessions standing in for the kernel's rows. A test helper:
// nothing outside tests imports it.
package sealtest

import (
	"context"
	"time"

	"github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
)

// Sessions answers a session row for any id: in App and Partition (Rows
// names the ones that differ, by id). It is the kernel's store as far as a
// module's codec reads it: the row's scope.
type Sessions struct {
	App, Partition string
	Rows           map[string]domain.Session
}

// GetSession implements domain.SessionReader.
func (s Sessions) GetSession(_ context.Context, id string) (domain.Session, error) {
	if r, ok := s.Rows[id]; ok {
		return r, nil
	}
	return domain.Session{ID: id, App: s.App, Partition: s.Partition}, nil
}

// Rig is a sealer over a fake key source, with the counters and faults the
// source has.
type Rig struct {
	Sealer domain.ModuleSealer
	Fake   *ciphertest.Fake
	Cipher domain.ContentCipher
	Clock  *ciphertest.Clock
}

// New is a rig whose sessions are of app "app" and partition "p1".
func New() *Rig { return NewWith(Sessions{App: "app", Partition: "p1"}) }

// NewWith is a rig over the given sessions.
func NewWith(sessions domain.SessionReader) *Rig {
	clock := ciphertest.NewClock(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	fake := ciphertest.NewFake(clock)
	c := cipher.New(fake, clock)
	return &Rig{Sealer: domain.ModuleSealer{Cipher: c, Sessions: sessions}, Fake: fake, Cipher: c, Clock: clock}
}
