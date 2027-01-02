// Package convertertest is the contract test suite for
// domain.AttachmentConverter (docs/2026-12-26-design-attachments.md §15.3)
// and its in-memory implementation.
package convertertest

import (
	"context"
	"strings"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// Call is one call a Memory converter had.
type Call struct {
	Ref  string
	Want domain.AttachmentConvertWant
}

// Memory is an in-memory domain.AttachmentConverter with the failure modes
// an outside converter has: down, one call failing, a done context, a result
// past the bound. It reads the file through the ranged read it is handed
// (never more than the bound and a byte) and answers one text part, its
// Transform of the text. It counts what it was asked. Safe for concurrent
// use.
type Memory struct {
	name      string
	Transform func(text string) string

	mu      sync.Mutex
	down    bool
	failing int
	calls   []Call
	reads   int
}

var _ domain.AttachmentConverter = (*Memory)(nil)

// NewMemory is a converter called name whose result is "converted: " and the
// file's text (transform nil), or transform of it.
func NewMemory(name string, transform func(string) string) *Memory {
	if transform == nil {
		transform = func(s string) string { return "converted: " + s }
	}
	return &Memory{name: name, Transform: transform}
}

// SetDown makes every call answer unavailable until it is set false.
func (m *Memory) SetDown(down bool) { m.mu.Lock(); m.down = down; m.mu.Unlock() }

// FailNext makes the next n calls answer unavailable.
func (m *Memory) FailNext(n int) { m.mu.Lock(); m.failing = n; m.mu.Unlock() }

// Calls is every call the converter has had, failed ones included.
func (m *Memory) Calls() []Call {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Call(nil), m.calls...)
}

// Count is how many calls the converter has had.
func (m *Memory) Count() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.calls) }

// Reads is how many ranged reads the converter made.
func (m *Memory) Reads() int { m.mu.Lock(); defer m.mu.Unlock(); return m.reads }

// Name implements domain.AttachmentConverter.
func (m *Memory) Name() string { return m.name }

// Convert implements domain.AttachmentConverter.
func (m *Memory) Convert(ctx context.Context, src domain.AttachmentConvertSource, want domain.AttachmentConvertWant) ([]domain.Part, error) {
	m.mu.Lock()
	m.calls = append(m.calls, Call{Ref: src.Ref, Want: want})
	down := m.down
	if m.failing > 0 {
		m.failing--
		down = true
	}
	m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, domain.Unavailable("the conversion was cut short", err)
	}
	if down {
		return nil, domain.Unavailable("the converter is down", nil)
	}
	m.mu.Lock()
	m.reads++
	m.mu.Unlock()
	r, err := src.ReadRange(ctx, 0, want.MaxBytes+1)
	if err != nil {
		return nil, err
	}
	if int64(len(r.Data)) > want.MaxBytes {
		return nil, domain.New(domain.CodeConvertTooLarge, "the file is over the conversion bound")
	}
	text := m.Transform(string(r.Data))
	if strings.TrimSpace(text) == "" {
		return nil, domain.New(domain.CodeConverterInvalid, "the file converts to nothing")
	}
	return []domain.Part{{Type: domain.PartInputText, Text: text}}, nil
}
