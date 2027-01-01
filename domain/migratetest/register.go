package migratetest

import (
	"context"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// MemRegister is a domain.MigrationJobRegister in memory, with the faults a
// data step's resumption is proved against: one call failing, and a lease
// that is never given back (a migrator that was killed).
type MemRegister struct {
	mu   sync.Mutex
	recs map[string]memRecord
	fail map[string][]error
	puts int
}

type memRecord struct {
	value   string
	version int
}

// NewMemRegister is an empty register.
func NewMemRegister() *MemRegister {
	return &MemRegister{recs: map[string]memRecord{}, fail: map[string][]error{}}
}

// FailNext makes the n-th next call of op ("Get", "Put" or "Delete"; n from
// 1, so 1 is the very next) answer err, once.
func (r *MemRegister) FailNext(op string, n int, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	q := r.fail[op]
	for len(q) < n {
		q = append(q, nil)
	}
	q[n-1] = err
	r.fail[op] = q
}

func (r *MemRegister) take(op string) error {
	q := r.fail[op]
	if len(q) == 0 {
		return nil
	}
	err := q[0]
	r.fail[op] = q[1:]
	return err
}

// Value is a record's value, for a test to read.
func (r *MemRegister) Value(name string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.recs[name]
	return rec.value, ok
}

// Puts is how many puts succeeded.
func (r *MemRegister) Puts() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.puts
}

// Get implements domain.MigrationJobRegister.
func (r *MemRegister) Get(_ context.Context, name string) (string, int, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.take("Get"); err != nil {
		return "", 0, false, err
	}
	rec, ok := r.recs[name]
	return rec.value, rec.version, ok, nil
}

// Put implements domain.MigrationJobRegister: one winner per version.
func (r *MemRegister) Put(_ context.Context, name, value string, version int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.take("Put"); err != nil {
		return err
	}
	if r.recs[name].version != version {
		return domain.MigrateRunning("another run changed the job " + name)
	}
	r.recs[name] = memRecord{value: value, version: version + 1}
	r.puts++
	return nil
}

// Delete implements domain.MigrationJobRegister.
func (r *MemRegister) Delete(_ context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.take("Delete"); err != nil {
		return err
	}
	delete(r.recs, name)
	return nil
}

var _ domain.MigrationJobRegister = (*MemRegister)(nil)

// Clock is a domain.Clock a test moves by hand.
type Clock struct {
	mu sync.Mutex
	t  time.Time
}

// NewClock is a clock at a fixed time.
func NewClock() *Clock { return &Clock{t: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)} }

// Now implements domain.Clock.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Advance moves the clock.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}
