package coding_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
)

// A disposable workspace (coding.workspace.keep_work: false, remote_disposable.go): on a backend that keeps no disk,
// opened with a push of none and a credential that only reads, it is never saved and never pushes; an idle stop and
// a close just end the host, and a host that ends is reported lost, with nothing saved, and not built again.

func keepNoWork() *coding.WorkspaceSection {
	no := false
	return &coding.WorkspaceSection{KeepWork: &no}
}

// disposableWorld is an unkept backend (an idle end at two hours, a lifetime of eight) with a read-only repository
// (push none) and the opt-in, a host up for p.w1 with a file written and not committed.
func disposableWorld(t *testing.T) (*hostWorld, *coding.Module) {
	t.Helper()
	h := newHostsOf(t, daemontest.Config{})
	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh", Push: coding.PushNone}
	h.set.s.Workspace = keepNoWork()
	h.prov.SetCapabilities(unkeptCaps())
	m := h.nodeTuned("node-a", nil)
	h.up(m, "p.w1")
	_, err := h.callAs(m, "p.w1", "w1", "write", map[string]any{"path": "work.txt", "content": "work\n"})
	require.NoError(t, err)
	return h, m
}

// The open is allowed with the opt-in where push none is refused without it (the default stays).
func TestADisposableWorkspaceOpensWhereAPushlessOneIsRefused(t *testing.T) {
	h := newHostsOf(t, daemontest.Config{})
	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh", Push: coding.PushNone}
	h.prov.SetCapabilities(unkeptCaps())
	m := h.nodeTuned("node-a", nil)

	_, err := m.Open(context.Background(), hostRef, "p.w1", coding.OpenInput{Repo: "app"})
	require.Error(t, err)
	assert.Equal(t, coding.CodeUnkeptNoSave, domain.As(err).Code, "without the opt-in the refusal is what it was")
	assert.Contains(t, domain.As(err).Reason, "coding.workspace.keep_work: false", "and it says how a lost workspace is asked for")

	h.set.s.Workspace = keepNoWork()
	w, err := m.Open(context.Background(), hostRef, "p.w2", coding.OpenInput{Repo: "app"})
	require.NoError(t, err)
	assert.True(t, coding.PolicyOf(w).Disposable, "the workspace keeps the opt-in for its life")

	h.set.s.Workspace = &coding.WorkspaceSection{}
	_, err = m.Open(context.Background(), hostRef, "p.w3", coding.OpenInput{Repo: "app"})
	assert.Equal(t, coding.CodeUnkeptNoSave, domain.As(err).Code, "unset is the default")
}

// The opt-in means nothing, and is refused, where a save would be possible or nothing is lost.
func TestTheOptInIsRefusedWhereItContradictsTheRepositoryOrTheBackend(t *testing.T) {
	h := newHostsOf(t, daemontest.Config{})
	h.set.s.Workspace = keepNoWork()
	h.prov.SetCapabilities(unkeptCaps())
	m := h.nodeTuned("node-a", nil)

	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh", Push: coding.PushBranch}
	_, err := m.Open(context.Background(), hostRef, "p.w1", coding.OpenInput{Repo: "app"})
	require.Error(t, err)
	assert.Equal(t, coding.CodeDisposable, domain.As(err).Code)
	assert.Contains(t, domain.As(err).Reason, "push to none")
	_, gerr := h.store.Get(context.Background(), "p.w1")
	assert.True(t, domain.HasCode(gerr, coding.CodeWorkspaceNotFound), "no row was made")

	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh", Push: coding.PushNone}
	h.prov.SetCapabilities(provision.DockerCapabilities())
	_, err = m.Open(context.Background(), hostRef, "p.w2", coding.OpenInput{Repo: "app"})
	require.Error(t, err)
	assert.Equal(t, coding.CodeDisposable, domain.As(err).Code)
	assert.Contains(t, domain.As(err).Reason, "keeps a host's disk")
}

// A settings document that asks for the opt-in beside a repository that pushes, or for local workspaces, is refused at the write.
func TestTheSettingsRefuseTheOptInBesideAPushingRepository(t *testing.T) {
	no := false
	c := coding.Config{Repos: map[string]coding.Repo{"app": {URL: gitRemote}}, Workspace: &coding.WorkspaceSection{Provisioner: "agentcore", KeepWork: &no}}
	d := c.SettingsDetails()
	require.NotEmpty(t, d)
	assert.Contains(t, fmt.Sprint(d), "repo.app.push")

	c.Repos["app"] = coding.Repo{URL: gitRemote, Push: coding.PushNone}
	assert.Empty(t, c.SettingsDetails())

	c.Workspace.Provisioner = ""
	d = c.SettingsDetails()
	require.NotEmpty(t, d, "a local workspace has nothing to lose on purpose")
	assert.Contains(t, fmt.Sprint(d), "workspace.keep_work")
}

// The daemon is told no save ref (the setup did reach it).
func TestTheDaemonOfADisposableWorkspaceIsToldNoSaveRef(t *testing.T) {
	h, _ := disposableWorld(t)
	assert.NotEmpty(t, h.d.Control().Branch(), "the setup reached the daemon")
	assert.Empty(t, h.d.Control().SaveBranch(), "and named no save ref")
	assert.Equal(t, 0, h.d.Saves())
}

// An idle host is ended with no save made or tried; the host is destroyed, the row is lost with words that say
// nothing was saved, and the actor is told so.
func TestAnIdleDisposableHostIsEndedWithoutASave(t *testing.T) {
	h, m := disposableWorld(t)
	w := h.row("p.w1")
	ref := h.refOf(w)
	before := len(h.poster.seen())

	h.idle(m)
	w2 := h.row("p.w1")
	assert.Equal(t, 0, h.d.Saves(), "no save reached the daemon")
	assert.Equal(t, 0, count(h.toolsCalled(), "git_push"))
	assert.False(t, h.refExists(w.Branch), "nothing was pushed")
	assert.Equal(t, coding.HostLost, w2.Host.State)
	assert.Contains(t, w2.Host.Reason, "nothing was saved")
	assert.Equal(t, provision.StateGone, h.stateOf(ref), "the host is ended")
	assert.Equal(t, 1, h.prov.Calls(provision.OpDestroy))
	assert.Empty(t, w2.Host.ID, "the row keeps no handle of a host that is gone")

	posts := h.poster.seen()
	require.Greater(t, len(posts), before, "the actor is told")
	last := posts[len(posts)-1]
	assert.Equal(t, "lost", last["host"])
	assert.Contains(t, fmt.Sprint(last["reason"]), "nothing was saved")

	h.clock.Advance(coding.DefaultIdleStop * 4)
	require.NoError(t, m.Reconcile(context.Background()))
	assert.Equal(t, 0, h.d.Saves(), "nor at a later look")
}

// The operation after the end is refused, saying why and what to do, and no host is built from a save that never was.
func TestTheOperationAfterADisposableHostEndedIsRefusedNotRebuilt(t *testing.T) {
	h, m := disposableWorld(t)
	h.idle(m)
	gen := h.row("p.w1").Host.Generation

	r, err := h.callAs(m, "p.w1", "after", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.NotEqual(t, coding.CodeHostStarting, r.Error.Code, "no host is built again")
	assert.Contains(t, r.Error.Reason, "disposable")
	assert.Contains(t, r.Error.Reason, "nothing on its host was saved")
	assert.Contains(t, r.Error.Reason, "Open a new workspace")
	w := h.row("p.w1")
	assert.Equal(t, gen, w.Host.Generation)
	assert.Equal(t, coding.HostLost, w.Host.State)
	assert.Equal(t, 0, h.d.Saves())
}

// A host the backend ended (its lifetime, or anything else) is lost the same way: never recycled before, never rebuilt.
func TestADisposableHostTheBackendEndedIsReportedLostAndNotBuiltAgain(t *testing.T) {
	h, m := disposableWorld(t)
	w := h.row("p.w1")
	h.prov.Lose(h.refOf(w))
	h.d.RestartLosingTree()
	h.clock.Advance(2 * time.Hour)
	require.NoError(t, m.Reconcile(context.Background()))
	w = h.row("p.w1")
	require.Equal(t, coding.HostLost, w.Host.State)
	assert.Contains(t, w.Host.Reason, "nothing was saved")

	r, err := h.callAs(m, "p.w1", "after", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.NotEqual(t, coding.CodeHostStarting, r.Error.Code)
	assert.Contains(t, r.Error.Reason, "Open a new workspace")
	assert.Equal(t, w.Host.Generation, h.row("p.w1").Host.Generation)
	assert.Equal(t, 0, h.d.Saves())
}

// A host is not recycled before the backend's lifetime: a recycle is a save. It is used (a process runs) so that the
// idle stop does not end it first, and the lifetime's window passes with no save.
func TestADisposableHostIsNotRecycledBeforeTheBackendsLifetime(t *testing.T) {
	h, m := disposableWorld(t)
	h.start(m, "p.w1", "sleep 600")
	h.clock.Advance(8*time.Hour - 20*time.Minute) // inside the window an ordinary host is recycled in
	require.NoError(t, m.Reconcile(context.Background()))
	assert.Equal(t, 0, h.d.Saves())
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy), "not recycled")
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
}

// A close ends the host and saves nothing, and says so.
func TestClosingADisposableWorkspaceEndsItsHostWithoutASave(t *testing.T) {
	h, m := disposableWorld(t)
	w := h.row("p.w1")
	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)

	assert.Equal(t, 0, h.d.Saves(), "no save reached the daemon")
	assert.Equal(t, 0, count(h.toolsCalled(), "git_push"))
	assert.False(t, h.refExists(w.Branch))
	saved, _ := r.flag(t, "saved")
	assert.False(t, saved)
	assert.Contains(t, r.text(t), "disposable")
	assert.Contains(t, r.text(t), "nothing is saved")
	w2 := h.row("p.w1")
	assert.Equal(t, coding.StateClosed, w2.State)
	assert.Equal(t, coding.HostClosed, w2.Host.State)
	assert.Empty(t, h.hosts(t), "the host is destroyed")
	assert.NotContains(t, h.logs.String(), "was not saved", "no warning: losing it was the intent")
}

// A session's close, which cannot be refused, and a host still up after it are no other way to a save.
func TestAnEndedDisposableWorkspaceWhoseHostWasLeftUpIsDestroyedNotSaved(t *testing.T) {
	h, m := disposableWorld(t)
	require.NoError(t, m.Reconcile(context.Background()))
	_, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	h.clock.Advance(time.Hour)
	require.NoError(t, m.Reconcile(context.Background()))
	assert.Equal(t, 0, h.d.Saves())
}

// A push is refused with its own code, saying why and what to do, and reaches neither a person nor the host.
func TestAPushOfADisposableWorkspaceIsRefused(t *testing.T) {
	h, m := disposableWorld(t)
	r, err := h.call(m, "p.w1", "push", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeDisposablePush, r.Error.Code)
	assert.Contains(t, r.Error.Reason, "disposable")
	assert.Contains(t, r.Error.Reason, "report what the checks found")
	assert.Equal(t, 0, count(h.toolsCalled(), "git_push"))
	assert.Equal(t, 0, h.d.Saves())
}
