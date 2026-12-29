// Package recrypt is the recrypt command's engine
// (docs/2026-12-26-design-content-encryption.md §12, wave C10): the job that
// makes what a scope holds at rest conform to its current keys. It re-seals
// every sealed value under the data key's current version and, when the
// digest key is replaced (decision D15; this is the only way it ever is),
// re-hashes every keyed ref and state hash under the new generation.
//
// The job is a record the engine keeps in a register with one winner per
// version (the node records of the secret plane): the plan, which plane the
// walk is in and its cursor, and the lease of the node that works. Every
// call works a bounded number of rows and hands the job back, so a node
// that stops, or dies, is followed by a call (on it or any node) that
// resumes at the cursor once the lease has lapsed; two nodes never work one
// scope. What the planes do is idempotent convergence on the scope's current
// keys, so the job needs to remember no more than where it is.
//
// The phases: settle (the other nodes' key caches refresh, so none writes
// under the old key from then on), convert (every plane walks once), verify
// (every plane walks again, until a pass changes nothing), sweep (the blobs
// the old generation named are deleted) and done.
//
// It imports domain only.
package recrypt

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Defaults.
const (
	// DefaultBudget is the most rows or blobs one call reads.
	DefaultBudget = 500
	// DefaultLease is how long a call holds a scope; it is renewed at each
	// batch, so only a node that died leaves one to lapse.
	DefaultLease = 2 * time.Minute
	// DefaultSettle is how long the settle phase waits for the key caches of
	// the other nodes (content.cipher's key TTL).
	DefaultSettle = 5 * time.Minute
)

// JobPrefix is the name prefix of the job records in the register; the
// secret plane reserves it (domain.NodeSecretNames).
const JobPrefix = domain.NodeRecryptJobPrefix

// Register is the durable register of the jobs: one winner per version.
type Register interface {
	// Get is a job's value and version; found is false when there is none.
	Get(ctx context.Context, name string) (value string, version int, found bool, err error)
	// Put stores value only when the record is at version (0: none), and
	// answers CodeRecryptRunning when it is not.
	Put(ctx context.Context, name, value string, version int) error
	// Delete removes the record.
	Delete(ctx context.Context, name string) error
}

// Engine is the recrypt of one node.
type Engine struct {
	Jobs   Register
	Source domain.KeySource
	Cipher domain.ContentCipher
	// Planes are walked in order; a plane that is also a RefMaker makes the
	// follower of refs the others use.
	Planes []domain.RecryptPlane
	Clock  domain.Clock
	// Node names this node in a lease.
	Node   string
	Lease  time.Duration
	Settle time.Duration
	// Forget drops the cipher's cached keys of a scope after the engine made
	// a version or a generation (nil: the cipher keeps its own TTL).
	Forget domain.KeyForgetter
	calls  atomic.Int64
}

// RefMaker is a plane that makes the follower of refs of a job.
type RefMaker interface {
	Refs(scope domain.ScopeKey, plan domain.RecryptPlan) domain.RecryptRefs
}

var _ domain.Recrypter = (*Engine)(nil)

func (e *Engine) lease() time.Duration {
	if e.Lease > 0 {
		return e.Lease
	}
	return DefaultLease
}

func (e *Engine) settle() time.Duration {
	if e.Settle > 0 {
		return e.Settle
	}
	return DefaultSettle
}

// JobName is the register's name for a scope's job.
func JobName(s domain.RecryptScope) string {
	sum := sha256.Sum256([]byte(s.Key()))
	return JobPrefix + hex.EncodeToString(sum[:12])
}

func checkScope(app, partition string) (domain.RecryptScope, error) {
	s := domain.RecryptScope{App: app, Partition: partition}
	if app == "" {
		return s, domain.Invalid("a recrypt names an app", domain.FieldDetail("app", "required", "the app whose content is recrypted"))
	}
	if !s.Key().Valid() {
		return s, domain.Invalid("a recrypt names an app, and a partition of it", domain.FieldDetail("app", "format", "an app name and a partition key a scope admits"))
	}
	return s, nil
}

func (e *Engine) load(ctx context.Context, s domain.RecryptScope) (*domain.RecryptJob, int, error) {
	v, ver, found, err := e.Jobs.Get(ctx, JobName(s))
	if err != nil || !found {
		return nil, 0, err
	}
	var j domain.RecryptJob
	if err := json.Unmarshal([]byte(v), &j); err != nil {
		return nil, 0, domain.Internal("a recrypt job record is not one", err)
	}
	return &j, ver, nil
}

func (e *Engine) save(ctx context.Context, j *domain.RecryptJob, ver int) error {
	j.UpdatedAt = e.Clock.Now().UTC()
	b, err := json.Marshal(j)
	if err != nil {
		return domain.Internal("a recrypt job did not encode", err)
	}
	return e.Jobs.Put(ctx, JobName(j.Scope), string(b), ver)
}

func running(s domain.RecryptScope, why string) error {
	return domain.New(domain.CodeRecryptRunning, "a recrypt of "+string(s.Key())+" is "+why).WithRetryable(true)
}

// Do implements domain.Recrypter.
func (e *Engine) Do(ctx context.Context, cmd domain.RecryptCmd) (domain.RecryptAnswer, error) {
	scope, err := checkScope(cmd.App, cmd.Partition)
	if err != nil {
		return domain.RecryptAnswer{}, err
	}
	budget := cmd.Budget
	if budget <= 0 {
		budget = DefaultBudget
	}
	now := e.Clock.Now().UTC()
	holder := e.Node + "/" + strconv.FormatInt(e.calls.Add(1), 10)
	job, ver, err := e.load(ctx, scope)
	if err != nil {
		return domain.RecryptAnswer{}, err
	}
	if job != nil && job.Holder != "" && now.Before(job.LeaseUntil) {
		return domain.RecryptAnswer{}, running(scope, "held by "+job.Holder+" until "+job.LeaseUntil.Format(time.RFC3339))
	}
	if job == nil {
		if job, err = e.start(ctx, scope, cmd, now); err != nil {
			return domain.RecryptAnswer{}, err
		}
		ver = 0
	} else if cmd.Rotate || cmd.ReplaceDigestKey {
		return domain.RecryptAnswer{}, running(scope, "unfinished: call without --rotate and --replace-digest-key to finish it")
	}
	job.Holder, job.LeaseUntil = holder, now.Add(e.lease())
	if err := e.save(ctx, job, ver); err != nil {
		return domain.RecryptAnswer{}, e.lost(scope, err)
	}
	ver++
	if e.Forget != nil {
		// the keys this node holds were read before the job began (or before the
		// node that began it moved them): the job converges on what the source
		// answers now
		e.Forget.Forget(scope.Key())
	}
	ans := domain.RecryptAnswer{Scope: scope}
	err = e.work(ctx, job, &ver, budget, &ans)
	// hand the lease back: the next call, on any node, resumes at the cursor
	if rerr := e.release(ctx, job, ver, ans.Done); rerr != nil && err == nil {
		err = rerr
	}
	ans.Plan, ans.Phase = job.Plan, job.Phase
	ans.Totals = totals(job)
	return ans, err
}

func (e *Engine) lost(s domain.RecryptScope, err error) error {
	if domain.HasCode(err, domain.CodeRecryptRunning) {
		return running(s, "worked by another call")
	}
	return err
}

func (e *Engine) release(ctx context.Context, job *domain.RecryptJob, ver int, done bool) error {
	// a done job leaves nothing behind: its work is complete
	ctx = context.WithoutCancel(ctx)
	if done {
		return e.Jobs.Delete(ctx, JobName(job.Scope))
	}
	job.Holder, job.LeaseUntil = "", time.Time{}
	return e.save(ctx, job, ver)
}

// start makes the job: the keys are rotated or replaced (the one place the
// engine changes a key), and the plan names the keys the walk converges on.
func (e *Engine) start(ctx context.Context, s domain.RecryptScope, cmd domain.RecryptCmd, now time.Time) (*domain.RecryptJob, error) {
	key := s.Key()
	if (cmd.Rotate || cmd.ReplaceDigestKey) && e.Source == nil {
		return nil, domain.New(domain.CodeRecryptStore, "this node's content keys are not made by a key source the recrypt can rotate or replace")
	}
	job := &domain.RecryptJob{Scope: s, StartedAt: now, Phase: domain.RecryptPhaseConvert}
	if e.Source == nil {
		return nil, domain.New(domain.CodeRecryptStore, "this node has no content key source")
	}
	cur, err := e.Source.DigestKey(ctx, key, 0)
	if err != nil {
		return nil, err
	}
	job.Plan.Digest = cur.Generation
	if cmd.ReplaceDigestKey {
		g, err := e.Source.ReplaceDigestKey(ctx, key)
		if err != nil {
			return nil, err
		}
		job.Plan.FromDigest, job.Plan.Digest = cur.Generation, g
	}
	if cmd.Rotate {
		if _, err := e.Source.Rotate(ctx, key); err != nil {
			return nil, err
		}
	}
	dk, err := e.Source.DataKey(ctx, key, 0)
	if err != nil {
		return nil, err
	}
	job.Plan.Version = dk.Version
	if cmd.Rotate || cmd.ReplaceDigestKey {
		job.Phase = domain.RecryptPhaseSettle
		job.SettleUntil = now.Add(e.settle())
	}
	return job, nil
}

func totals(j *domain.RecryptJob) map[string]domain.RecryptCount {
	out := map[string]domain.RecryptCount{}
	for k, v := range j.Read {
		c := out[k]
		c.Read = v
		out[k] = c
	}
	for k, v := range j.Changed {
		c := out[k]
		c.Changed = v
		out[k] = c
	}
	for k, v := range j.Swept {
		c := out[k]
		c.Swept = v
		out[k] = c
	}
	return out
}

func (e *Engine) env(job *domain.RecryptJob) (*domain.RecryptEnv, error) {
	key := job.Scope.Key()
	env := &domain.RecryptEnv{Scope: key, Plan: job.Plan, Cipher: e.Cipher, Pass: job.Pass}
	for _, p := range e.Planes {
		if m, ok := p.(RefMaker); ok {
			env.Refs = m.Refs(key, job.Plan)
			break
		}
	}
	return env, nil
}

// work is one call's share of the job.
func (e *Engine) work(ctx context.Context, job *domain.RecryptJob, ver *int, budget int, ans *domain.RecryptAnswer) error {
	env, err := e.env(job)
	if err != nil {
		return err
	}
	persist := func() error {
		job.LeaseUntil = e.Clock.Now().UTC().Add(e.lease())
		if err := e.save(ctx, job, *ver); err != nil {
			return e.lost(job.Scope, err)
		}
		*ver++
		return nil
	}
	if job.Phase == domain.RecryptPhaseSettle {
		if now := e.Clock.Now().UTC(); now.Before(job.SettleUntil) {
			ans.Until = job.SettleUntil
			return nil
		}
		job.Phase = domain.RecryptPhaseConvert
		if err := persist(); err != nil {
			return err
		}
	}
	if job.Read == nil {
		job.Read, job.Changed, job.Swept = map[string]int64{}, map[string]int64{}, map[string]int64{}
	}
	for budget > 0 {
		switch job.Phase {
		case domain.RecryptPhaseConvert, domain.RecryptPhaseVerify:
			if job.Plane >= len(e.Planes) {
				if job.PassChanged == 0 && job.Pass > 0 {
					job.Phase, job.Plane, job.Cursor = domain.RecryptPhaseSweep, 0, ""
					if !job.Plan.Replaced() {
						return e.finish(job, ans)
					}
				} else {
					job.Pass++
					env.Pass = job.Pass
					job.Phase, job.Plane, job.Cursor, job.PassChanged = domain.RecryptPhaseVerify, 0, "", 0
				}
				if err := persist(); err != nil {
					return err
				}
				continue
			}
			pl := e.Planes[job.Plane]
			if job.Read == nil {
				job.Read = map[string]int64{}
			}
			if job.Changed == nil {
				job.Changed = map[string]int64{}
			}
			r, err := pl.Step(ctx, env, job.Cursor, budget)
			job.Read[pl.Name()] += int64(r.Read)
			job.Changed[pl.Name()] += int64(r.Changed)
			job.PassChanged += int64(r.Changed)
			ans.Read += int64(r.Read)
			ans.Changed += int64(r.Changed)
			budget -= max(r.Read, 1)
			if err != nil {
				_ = persist()
				return err
			}
			if r.Done {
				job.Plane, job.Cursor = job.Plane+1, ""
			} else {
				job.Cursor = r.Next
			}
			if err := persist(); err != nil {
				return err
			}
		case domain.RecryptPhaseSweep:
			if job.Plane >= len(e.Planes) {
				return e.finish(job, ans)
			}
			pl := e.Planes[job.Plane]
			r, err := pl.Sweep(ctx, env, job.Cursor, budget)
			if job.Swept == nil {
				job.Swept = map[string]int64{}
			}
			job.Swept[pl.Name()] += int64(r.Swept)
			ans.Swept += int64(r.Swept)
			budget -= max(r.Read, 1)
			if err != nil {
				_ = persist()
				return err
			}
			if r.Done {
				job.Plane, job.Cursor = job.Plane+1, ""
			} else {
				job.Cursor = r.Next
			}
			if err := persist(); err != nil {
				return err
			}
		default:
			return domain.Internal("a recrypt job is in a phase it does not know: "+job.Phase, nil)
		}
	}
	return nil
}

func (e *Engine) finish(job *domain.RecryptJob, ans *domain.RecryptAnswer) error {
	job.Phase = domain.RecryptPhaseDone
	ans.Done = true
	return nil
}

// ---- status and retirement ---------------------------------------------------------------------

// Survey counts what the scope holds at rest by the key that made it.
func (e *Engine) survey(ctx context.Context, s domain.RecryptScope) (domain.RecryptHolds, error) {
	key := s.Key()
	held := domain.RecryptHolds{Versions: map[int]int64{}, Digests: map[int]int64{}}
	cur, err := e.Source.DigestKey(ctx, key, 0)
	if err != nil {
		return held, err
	}
	env := &domain.RecryptEnv{Scope: key, Cipher: e.Cipher, Survey: &held}
	dk, err := e.Source.DataKey(ctx, key, 0)
	if err != nil {
		return held, err
	}
	env.Plan = domain.RecryptPlan{Version: dk.Version, Digest: cur.Generation}
	for g := cur.Generation; g >= 1; g-- {
		env.Generations = append(env.Generations, g)
	}
	env.DigestAt = func(ctx context.Context, data []byte, g int) (string, error) {
		k, err := e.Source.DigestKey(ctx, key, g)
		if err != nil {
			return "", err
		}
		m := hmac.New(sha256.New, k.Key)
		m.Write(data)
		return hex.EncodeToString(m.Sum(nil)), nil
	}
	for _, m := range e.Planes {
		if r, ok := m.(RefMaker); ok {
			env.Refs = r.Refs(key, env.Plan)
		}
	}
	for _, pl := range e.Planes {
		c := ""
		for {
			r, err := pl.Step(ctx, env, c, DefaultBudget)
			if err != nil {
				return held, err
			}
			if r.Done {
				break
			}
			c = r.Next
		}
	}
	return held, nil
}

// Status implements domain.Recrypter.
func (e *Engine) Status(ctx context.Context, s domain.RecryptScope) (domain.RecryptStatus, error) {
	s, err := checkScope(s.App, s.Partition)
	if err != nil {
		return domain.RecryptStatus{}, err
	}
	job, _, err := e.load(ctx, s)
	if err != nil {
		return domain.RecryptStatus{}, err
	}
	st := domain.RecryptStatus{Scope: s, Job: job}
	key := s.Key()
	dk, err := e.Source.DataKey(ctx, key, 0)
	if err != nil {
		return st, err
	}
	dg, err := e.Source.DigestKey(ctx, key, 0)
	if err != nil {
		return st, err
	}
	st.Keys = domain.RecryptPlan{Version: dk.Version, Digest: dg.Generation}
	if st.Held, err = e.survey(ctx, s); err != nil {
		return st, err
	}
	return st, nil
}

// Retire implements domain.Recrypter: a key version or a digest generation
// is destroyed only when nothing at rest names it.
func (e *Engine) Retire(ctx context.Context, cmd domain.RetireCmd) error {
	s, err := checkScope(cmd.App, cmd.Partition)
	if err != nil {
		return err
	}
	if (cmd.Version == 0) == (cmd.Digest == 0) {
		return domain.Invalid("a retirement names a version or a digest generation, one of them", domain.FieldDetail("version", "required", "--version or --digest-generation"))
	}
	r, ok := e.Source.(domain.KeyRetirer)
	if !ok {
		return domain.New(domain.CodeRecryptStore, "this node's key source cannot destroy one key version: it destroys a whole scope only")
	}
	job, _, err := e.load(ctx, s)
	if err != nil {
		return err
	}
	if job != nil {
		return running(s, "unfinished: finish it before retiring a key")
	}
	st, err := e.Status(ctx, s)
	if err != nil {
		return err
	}
	inUse := func(what string) error {
		return domain.New(domain.CodeRecryptInUse, what+" is still named by content at rest; recrypt it first").WithRetryable(false)
	}
	if st.Held.Unreadable > 0 {
		return inUse("the scope holds values that do not open, so no key can be shown unused; a key")
	}
	key := s.Key()
	if cmd.Version != 0 {
		if cmd.Version == st.Keys.Version {
			return inUse("the current key version " + strconv.Itoa(cmd.Version))
		}
		if st.Held.Versions[cmd.Version] > 0 {
			return inUse("key version " + strconv.Itoa(cmd.Version))
		}
		return r.RetireVersion(ctx, key, cmd.Version)
	}
	if cmd.Digest == st.Keys.Digest {
		return inUse("the current digest generation " + strconv.Itoa(cmd.Digest))
	}
	if st.Held.Digests[cmd.Digest] > 0 {
		return inUse("digest generation " + strconv.Itoa(cmd.Digest))
	}
	return r.RetireDigest(ctx, key, cmd.Digest)
}
