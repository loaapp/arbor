package coding

import (
	"context"
	"sort"

	"github.com/loaapp/arbor/domain"
)

// A disposable workspace (coding.workspace.keep_work: false, docs/2026-12-15-design-remote-workspaces.md §5.6): a
// workspace on a host whose backend keeps no disk, opened to run fixed checks on an exact commit, whose result is an
// exit code and its output. Losing what it did is the intent, so it is never saved and never pushes:
//
//   - the open is allowed with no push (and is refused, CodeDisposable, where a save would be possible: a push of
//     branch, or a backend that keeps a disk, where the opt-in means nothing);
//   - saveHost, the one place that asks a host to save, answers "not asked" before it resolves a credential or
//     reaches the daemon, so a close, an idle stop, a lifetime end and a retry of any of them never save;
//   - the host is never recycled before the backend's lifetime (a recycle is a save and a rebuild);
//   - an idle stop and a close simply end the host; an idle one is a lost host that says why (hostDisposableIdleReason),
//     and a host the backend ended is lost the same way, and not built again: the next operation is refused, and the
//     actor's notice carries the reason, which says that nothing was saved;
//   - the setup sent to the daemon names no save ref and push none, and its credential is the read-only one;
//   - a push is refused before a person is asked or a host reached (CodeDisposablePush).
//
// What the opt-in does not change: every command is judged, sandboxed and held back from the network as it is for any
// workspace on a host.

// CodeDisposable refuses a disposable workspace that cannot be: the opt-in on a node's backend or repository where
// nothing is saved anyway, or where a save would be possible.
const CodeDisposable = "conflict.coding_disposable"

// CodeDisposablePush refuses a push of a disposable workspace: nothing it holds is delivered.
const CodeDisposablePush = "conflict.coding_disposable_push"

const (
	// hostDisposableIdleReason is on the row of an idle host that was ended, and in the actor's notice.
	hostDisposableIdleReason = "the host was ended because nobody was using it" + hostDisposableGoneWords
	hostDisposableGoneWords  = "; this workspace is disposable (coding.workspace.keep_work is false), so nothing was saved and its work is gone"
	disposableSaveWhy        = "this workspace is disposable (coding.workspace.keep_work is false): nothing is saved, so its work ends with its host"
	// disposableLostHint is what an agent reads after why a disposable workspace's host was lost.
	disposableLostHint = ". This workspace is disposable (coding.workspace.keep_work is false): nothing on its host was saved, so the work done there is gone and no operation builds another host for it. " +
		"Open a new workspace and run the checks again; the coding.host notice tells an agent when a host is made"
)

// disposable says w opted in to losing its work.
func disposable(w Workspace) bool { return PolicyOf(w).Disposable }

// disposableDetails are what the environment's configuration says against keep_work false, wherever it is written:
// a local workspace (nothing to lose), and a repository that may push (its work would be pushed).
func (c Config) disposableDetails() []domain.Detail {
	var d []domain.Detail
	if backendOf(c) == "" {
		d = append(d, domain.FieldDetail("workspace.keep_work", "conflict", "keep_work false is for a workspace on a host (coding.workspace.provisioner) whose backend keeps no disk; a local workspace's work is on the node's disk"))
	}
	var aliases []string
	for alias, r := range c.Repos {
		if r.PushOf() != PushNone {
			aliases = append(aliases, alias)
		}
	}
	sort.Strings(aliases)
	for _, alias := range aliases {
		d = append(d, domain.FieldDetail("repo."+alias+".push", "conflict", "keep_work false saves and pushes nothing: set the push to none, so the repository's credential need only read"))
	}
	return d
}

func disposableLocal() error {
	return domain.New(CodeDisposable, "coding.workspace.keep_work is false, and this environment's workspaces are local: a local workspace's work is on the node's disk, so there is nothing to lose on purpose; "+
		"set coding.workspace.provisioner to a backend that keeps no host disk (agentcore), or remove keep_work").WithRetryable(false).
		WithDetails(domain.FieldDetail("coding.workspace.keep_work", "conflict", "only for a workspace on a host"))
}

// disposableFit refuses the opt-in where it means nothing or contradicts the repository: on a backend that keeps a
// disk (the work is kept there already; use push none), and with a push of branch (a workspace that is saved and
// one that is lost are different workspaces: the environment says which).
func (m *Module) disposableFit(backend string, pol Policy) error {
	if m.capsOf(backend).KeepsDisk {
		return domain.New(CodeDisposable, "coding.workspace.keep_work is false, and the host backend "+backend+" keeps a host's disk: a workspace there is stopped and started again with its work, so nothing is lost on purpose; "+
			"remove keep_work (push none already means the work is not pushed), or use a backend that keeps no disk (agentcore)").WithRetryable(false).
			WithDetails(domain.FieldDetail("coding.workspace.keep_work", "conflict", "only on a backend that keeps no host disk"))
	}
	if pol.Repo.PushOf() == PushBranch {
		return domain.New(CodeDisposable, "coding.workspace.keep_work is false, so nothing this workspace does is saved or pushed, and its repository's push is branch (coding.repo.<alias>.push): "+
			"set the push to none, so the repository's credential need only read, or remove keep_work to keep the work").WithRetryable(false).
			WithDetails(domain.FieldDetail("coding.repo.push", "conflict", "none is required with keep_work false (it is branch)"))
	}
	return nil
}

// disposablePush is the refusal of a push of a disposable workspace, naming why and what to do.
func disposablePush() error {
	return domain.New(CodeDisposablePush, "this workspace is disposable (coding.workspace.keep_work is false): it never pushes and nothing it holds is saved, so the push is refused; "+
		"report what the checks found in your reply (their exit codes and output), or ask for a workspace whose environment keeps its work (coding.workspace.keep_work true and coding.repo.<alias>.push branch) to deliver changes").WithRetryable(false).
		WithDetails(domain.FieldDetail("push", "conflict", "a disposable workspace never pushes"))
}

// refuseDisposablePush refuses the push of the workspace the actor id names when it is disposable, before a person is
// asked or a host reached. A workspace that is not found or not disposable is left to the push's own path.
func (m *Module) refuseDisposablePush(ctx context.Context, actor string) error {
	w, err := m.rowOf(ctx, actor)
	if err != nil || !disposable(w) {
		return nil
	}
	return disposablePush()
}

// endDisposable ends w's open host with nothing saved: the host is lost, owing its destruction, for reason, and the
// actor is told by the notice. True when it was ended. Nothing in use (a call, a held wait, a running process) is
// ended, read again at this moment, and the row must still be due (stillDue).
func (m *Module) endDisposable(ctx context.Context, w Workspace, reason string, stillDue func(Workspace) bool) (bool, error) {
	cur, err := m.d.Store.Get(ctx, w.Actor)
	if err != nil {
		return false, err
	}
	if cur.Host.State != HostOpen || cur.State != StateOpen || !stillDue(cur) {
		return false, nil
	}
	if busy, err := m.inUseRow(ctx, cur); err != nil || busy {
		return false, err
	}
	m.rmu.Lock()
	if c := m.daemons[w.Actor]; c != nil {
		_ = c.d.Close()
		delete(m.daemons, w.Actor)
	}
	m.rmu.Unlock()
	m.amu.Lock()
	delete(m.active, w.Actor)
	m.amu.Unlock()
	if err := m.loseNow(ctx, cur, reason, true); err != nil {
		return false, err
	}
	after, err := m.d.Store.Get(ctx, w.Actor)
	if err != nil {
		return false, err
	}
	return after.Host.State == HostLost && after.Host.Reason == reason, nil
}
