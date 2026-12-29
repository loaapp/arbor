package recrypt_test

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contentcipher "github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/content/recrypt"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
)

// memRegister is a Register in memory with one winner per version.
type memRegister struct {
	mu   sync.Mutex
	vals map[string]string
	vers map[string]int
}

func newRegister() *memRegister {
	return &memRegister{vals: map[string]string{}, vers: map[string]int{}}
}

func (r *memRegister) Get(_ context.Context, name string) (string, int, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vals[name]
	return v, r.vers[name], ok, nil
}

func (r *memRegister) Put(_ context.Context, name, value string, version int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.vers[name] != version {
		return domain.New(domain.CodeRecryptRunning, "stale")
	}
	r.vals[name], r.vers[name] = value, version+1
	return nil
}

func (r *memRegister) Delete(_ context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.vals, name)
	delete(r.vers, name)
	return nil
}

// rowsPlane is a plane of n rows; each pass over it "changes" the first
// changing[pass] of them, and it records every cursor it was called with.
type rowsPlane struct {
	name     string
	n        int
	changing []int
	mu       sync.Mutex
	passes   int
	seen     []string
	swept    int
	failAt   int // a Step that reads this row fails once
}

func (p *rowsPlane) Name() string { return p.name }

func (p *rowsPlane) Step(_ context.Context, env *domain.RecryptEnv, cursor string, budget int) (domain.RecryptResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen = append(p.seen, cursor)
	from := 0
	if cursor != "" {
		from, _ = strconv.Atoi(cursor)
	}
	if env.Survey != nil {
		env.Survey.Versions[env.Plan.Version] += int64(p.n)
		return domain.RecryptResult{Done: true, Read: p.n}, nil
	}
	to := min(from+budget, p.n)
	if p.failAt != 0 && to >= p.failAt && from < p.failAt {
		p.failAt = 0
		return domain.RecryptResult{Read: p.failAt}, domain.Unavailable("the store blinked", nil)
	}
	res := domain.RecryptResult{Read: to - from}
	pass := p.passes
	for i := from; i < to; i++ {
		if pass < len(p.changing) && i < p.changing[pass] {
			res.Changed++
		}
	}
	if to >= p.n {
		res.Done = true
		p.passes++
	} else {
		res.Next = strconv.Itoa(to)
	}
	return res, nil
}

func (p *rowsPlane) Sweep(context.Context, *domain.RecryptEnv, string, int) (domain.RecryptResult, error) {
	p.swept++
	return domain.RecryptResult{Done: true, Swept: 3}, nil
}

type rig struct {
	clock  *ciphertest.Clock
	source *ciphertest.Fake
	reg    *memRegister
	plane  *rowsPlane
}

func newRig(plane *rowsPlane) *rig {
	clock := ciphertest.NewClock(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	return &rig{clock: clock, source: ciphertest.NewFake(clock), reg: newRegister(), plane: plane}
}

func (r *rig) engine(node string) *recrypt.Engine {
	return &recrypt.Engine{Jobs: r.reg, Source: r.source, Cipher: contentcipher.New(r.source, r.clock),
		Planes: []domain.RecryptPlane{r.plane}, Clock: r.clock, Node: node, Settle: time.Minute, Lease: 2 * time.Minute}
}

const app = "keeper"

// A rotated scope waits for the other nodes' key caches before any plane
// is walked, then converts, verifies until a pass changes nothing, and is
// done: the job leaves no record.
func TestARotationSettlesConvertsAndVerifies(t *testing.T) {
	ctx := context.Background()
	r := newRig(&rowsPlane{name: "rows", n: 10, changing: []int{10}})
	e := r.engine("a")
	ans, err := e.Do(ctx, domain.RecryptCmd{App: app, Partition: "ash", Rotate: true, Budget: 4})
	require.NoError(t, err)
	assert.Equal(t, domain.RecryptPhaseSettle, ans.Phase)
	assert.False(t, ans.Done)
	assert.False(t, ans.Until.IsZero(), "the answer says when the settle ends")
	assert.Empty(t, r.plane.seen, "nothing is walked while the other nodes' caches may hold the old key")
	assert.Equal(t, 2, ans.Plan.Version, "the rotation made version 2")

	r.clock.Advance(ans.Until.Sub(r.clock.Now()) + time.Second)
	for i := 0; i < 100 && !ans.Done; i++ {
		ans, err = e.Do(ctx, domain.RecryptCmd{App: app, Partition: "ash", Budget: 4})
		require.NoError(t, err)
	}
	require.True(t, ans.Done)
	assert.Equal(t, int64(10), ans.Totals["rows"].Changed, "the first pass changed ten, the verify pass none")
	assert.Equal(t, int64(20), ans.Totals["rows"].Read, "a convert pass and a verify pass")
	_, _, found, _ := r.reg.Get(ctx, recrypt.JobName(domain.RecryptScope{App: app, Partition: "ash"}))
	assert.False(t, found, "a finished job leaves no record")
	assert.Zero(t, r.plane.swept, "a rotation re-hashes nothing, so there is nothing to sweep")
}

// A verify pass that still finds something to change is followed by another.
func TestAVerifyPassThatChangesSomethingRunsAgain(t *testing.T) {
	ctx := context.Background()
	r := newRig(&rowsPlane{name: "rows", n: 5, changing: []int{5, 2, 0}})
	e := r.engine("a")
	var ans domain.RecryptAnswer
	var err error
	for i := 0; i < 100 && !ans.Done; i++ {
		ans, err = e.Do(ctx, domain.RecryptCmd{App: app, Budget: 100})
		require.NoError(t, err)
	}
	require.True(t, ans.Done)
	assert.Equal(t, 3, r.plane.passes, "convert, a verify that changed two, a verify that changed none")
}

// A digest replacement sweeps after a clean verify, and only then.
func TestAReplacedDigestKeySweepsAfterTheVerify(t *testing.T) {
	ctx := context.Background()
	r := newRig(&rowsPlane{name: "rows", n: 3, changing: []int{3}})
	e := r.engine("a")
	ans, err := e.Do(ctx, domain.RecryptCmd{App: app, ReplaceDigestKey: true})
	require.NoError(t, err)
	assert.Equal(t, 2, ans.Plan.Digest)
	assert.Equal(t, 1, ans.Plan.FromDigest)
	assert.True(t, ans.Plan.Replaced())
	r.clock.Advance(ans.Until.Sub(r.clock.Now()) + time.Second)
	for i := 0; i < 100 && !ans.Done; i++ {
		ans, err = e.Do(ctx, domain.RecryptCmd{App: app})
		require.NoError(t, err)
	}
	require.True(t, ans.Done)
	assert.Equal(t, 1, r.plane.swept)
	assert.Equal(t, int64(3), ans.Swept)
}

// A node that stops between two calls is followed by another node, which
// resumes at the cursor the job holds.
func TestAJobResumesAtItsCursorOnAnotherNode(t *testing.T) {
	ctx := context.Background()
	r := newRig(&rowsPlane{name: "rows", n: 10, changing: []int{10}})
	a := r.engine("a")
	_, err := a.Do(ctx, domain.RecryptCmd{App: app, Budget: 4})
	require.NoError(t, err)
	assert.Equal(t, []string{""}, r.plane.seen)
	b := r.engine("b") // another node's engine, the same register
	_, err = b.Do(ctx, domain.RecryptCmd{App: app, Budget: 4})
	require.NoError(t, err)
	assert.Equal(t, []string{"", "4"}, r.plane.seen, "the second call began where the first ended")
}

// Two calls never work one scope: a lease that has not lapsed refuses the
// second, and a node that died is followed once the lease has.
func TestTwoNodesNeverWorkOneScope(t *testing.T) {
	ctx := context.Background()
	r := newRig(&rowsPlane{name: "rows", n: 10, changing: []int{10}})
	// a node took the lease and died: its job is in the register, held
	name := recrypt.JobName(domain.RecryptScope{App: app})
	_, err := r.engine("dead").Do(ctx, domain.RecryptCmd{App: app, Budget: 4})
	require.NoError(t, err)
	v, ver, _, _ := r.reg.Get(ctx, name)
	held := v[:len(v)-1] + `,"holder":"dead/1","lease_until":"` + r.clock.Now().Add(2*time.Minute).Format(time.RFC3339Nano) + `"}`
	require.NoError(t, r.reg.Put(ctx, name, held, ver))

	_, err = r.engine("b").Do(ctx, domain.RecryptCmd{App: app})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeRecryptRunning), "%v", err)
	assert.True(t, domain.IsRetryable(err))

	r.clock.Advance(3 * time.Minute)
	_, err = r.engine("b").Do(ctx, domain.RecryptCmd{App: app, Budget: 4})
	require.NoError(t, err, "the lease lapsed with the node that held it")
	assert.Equal(t, "4", r.plane.seen[len(r.plane.seen)-1])
}

// A call that names a rotation while a job is unfinished is refused rather
// than started over.
func TestARotationDuringAJobIsRefused(t *testing.T) {
	ctx := context.Background()
	r := newRig(&rowsPlane{name: "rows", n: 10, changing: []int{10}})
	e := r.engine("a")
	_, err := e.Do(ctx, domain.RecryptCmd{App: app, Budget: 4})
	require.NoError(t, err)
	_, err = e.Do(ctx, domain.RecryptCmd{App: app, Rotate: true})
	assert.True(t, domain.HasCode(err, domain.CodeRecryptRunning), "%v", err)
}

// A plane that fails keeps the job where it was: the next call retries the
// batch.
func TestAFailedBatchIsRetriedByTheNextCall(t *testing.T) {
	ctx := context.Background()
	r := newRig(&rowsPlane{name: "rows", n: 6, changing: []int{6}, failAt: 5})
	e := r.engine("a")
	_, err := e.Do(ctx, domain.RecryptCmd{App: app, Budget: 4})
	require.NoError(t, err)
	_, err = e.Do(ctx, domain.RecryptCmd{App: app, Budget: 4})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"))
	var ans domain.RecryptAnswer
	for i := 0; i < 20 && !ans.Done; i++ {
		ans, err = e.Do(ctx, domain.RecryptCmd{App: app, Budget: 4})
		require.NoError(t, err)
	}
	assert.True(t, ans.Done)
}

// A key version is retired only when nothing at rest names it.
func TestAKeyVersionIsRetiredOnlyWhenNothingNamesIt(t *testing.T) {
	ctx := context.Background()
	r := newRig(&rowsPlane{name: "rows", n: 2})
	e := r.engine("a")
	key := domain.PartitionScope(app, "ash")
	_, err := r.source.DataKey(ctx, key, 0)
	require.NoError(t, err)
	_, err = r.source.Rotate(ctx, key)
	require.NoError(t, err)
	// the survey says every sealed value is under the current version (2)
	err = e.Retire(ctx, domain.RetireCmd{App: app, Partition: "ash", Version: 2})
	assert.True(t, domain.HasCode(err, domain.CodeRecryptInUse), "the current version is never retired: %v", err)
	require.NoError(t, e.Retire(ctx, domain.RetireCmd{App: app, Partition: "ash", Version: 1}))
	_, err = r.source.DataKey(ctx, key, 1)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey))
	err = e.Retire(ctx, domain.RetireCmd{App: app, Partition: "ash"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a retirement names a version or a generation")
}

func TestARecryptNamesAnApp(t *testing.T) {
	r := newRig(&rowsPlane{name: "rows", n: 1})
	_, err := r.engine("a").Do(context.Background(), domain.RecryptCmd{})
	assert.True(t, domain.HasCode(err, "req.invalid"))
}
