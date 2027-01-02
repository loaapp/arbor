// Package scannertest is the contract test suite for domain.AttachmentScanner
// (docs/2026-12-26-design-attachments.md §15.2) and its in-memory
// implementation.
package scannertest

import (
	"context"
	"io"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// Decide is what a Memory scanner answers for a file's bytes.
type Decide func(c domain.AttachmentCandidate, data []byte) domain.AttachmentVerdict

// Memory is an in-memory domain.AttachmentScanner with the failure modes an
// outside scanner has: down, one call failing, a done context. It keeps what
// it was asked (the bytes of each candidate it read) for a test to assert on.
// Safe for concurrent use.
type Memory struct {
	name   string
	decide Decide

	mu      sync.Mutex
	down    bool
	failing int
	seen    [][]byte
	sources []string
}

var _ domain.AttachmentScanner = (*Memory)(nil)

// NewMemory is a scanner called name that answers by decide (nil: allow).
func NewMemory(name string, decide Decide) *Memory {
	if decide == nil {
		decide = func(domain.AttachmentCandidate, []byte) domain.AttachmentVerdict {
			return domain.AttachmentVerdict{Action: domain.AttachmentAllow}
		}
	}
	return &Memory{name: name, decide: decide}
}

// Refusing is a scanner that refuses a file holding marker.
func Refusing(name, marker, reason string) *Memory {
	return NewMemory(name, func(_ domain.AttachmentCandidate, data []byte) domain.AttachmentVerdict {
		if containsBytes(data, marker) {
			return domain.AttachmentVerdict{Action: domain.AttachmentRefuse, Reason: reason}
		}
		return domain.AttachmentVerdict{Action: domain.AttachmentAllow}
	})
}

// Replacing is a scanner that replaces every occurrence of old by new in a
// file (a redaction).
func Replacing(name, old, new string) *Memory {
	return NewMemory(name, func(_ domain.AttachmentCandidate, data []byte) domain.AttachmentVerdict {
		if !containsBytes(data, old) {
			return domain.AttachmentVerdict{Action: domain.AttachmentAllow}
		}
		return domain.AttachmentVerdict{Action: domain.AttachmentReplace, Replacement: replaceAll(data, old, new)}
	})
}

func containsBytes(data []byte, s string) bool { return indexOf(data, s) >= 0 }

func indexOf(data []byte, s string) int {
	for i := 0; i+len(s) <= len(data); i++ {
		if string(data[i:i+len(s)]) == s {
			return i
		}
	}
	return -1
}

func replaceAll(data []byte, old, new string) []byte {
	var out []byte
	for {
		i := indexOf(data, old)
		if i < 0 {
			return append(out, data...)
		}
		out = append(append(out, data[:i]...), new...)
		data = data[i+len(old):]
	}
}

// SetDown makes every call answer unavailable until it is set false.
func (m *Memory) SetDown(down bool) { m.mu.Lock(); m.down = down; m.mu.Unlock() }

// FailNext makes the next n calls answer unavailable.
func (m *Memory) FailNext(n int) { m.mu.Lock(); m.failing = n; m.mu.Unlock() }

// Calls is the number of calls the scanner has had, failed ones included.
func (m *Memory) Calls() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.sources) }

// Seen is the bytes of every candidate the scanner read, in order.
func (m *Memory) Seen() [][]byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]byte(nil), m.seen...)
}

// Sources is the Source of every candidate the scanner was handed, in order.
func (m *Memory) Sources() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.sources...)
}

// Name implements domain.AttachmentScanner.
func (m *Memory) Name() string { return m.name }

// Scan implements domain.AttachmentScanner.
func (m *Memory) Scan(ctx context.Context, c domain.AttachmentCandidate) (domain.AttachmentVerdict, error) {
	m.mu.Lock()
	m.sources = append(m.sources, c.Source)
	down := m.down
	if m.failing > 0 {
		m.failing--
		down = true
	}
	m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.AttachmentVerdict{}, domain.Unavailable("the scan was cut short", err)
	}
	if down {
		return domain.AttachmentVerdict{}, domain.Unavailable("the scanner is down", nil)
	}
	data, err := io.ReadAll(c.Reader)
	if err != nil {
		return domain.AttachmentVerdict{}, domain.Unavailable("the scanner could not read the file", err)
	}
	m.mu.Lock()
	m.seen = append(m.seen, data)
	m.mu.Unlock()
	return m.decide(c, data), nil
}
