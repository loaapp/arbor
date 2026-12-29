package coding

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding/host"
)

// CodeWorkspaceClosed is the refusal of a call held for a person's approval
// when the workspace it was for closed first: nothing is left to run it on.
const CodeWorkspaceClosed = "conflict.workspace_closed"

// heldOn is one call of an agent held for a person's approval of an
// operation on a workspace: the node keeps it in memory so the workspace
// is not idle while the call waits.
type heldOn struct {
	session module.SessionRef
	agent   string
	callID  string
	// checkAt is when the hold is next looked at (never before the workspace
	// is half way to its idle close).
	checkAt time.Time
}

// noteHold remembers that agent's call callID waits for a person's approval
// on workspace ws. The record is a hint: every use re-reads the agent's held
// calls, and a node that restarts loses it (the close then refuses the call,
// settleHeld).
func (m *Module) noteHold(session module.SessionRef, ws, agent, callID string) {
	m.amu.Lock()
	defer m.amu.Unlock()
	if m.holds == nil {
		m.holds = map[string]map[string]*heldOn{}
	}
	if m.holds[ws] == nil {
		m.holds[ws] = map[string]*heldOn{}
	}
	m.holds[ws][callID] = &heldOn{session: session, agent: agent, callID: callID}
}

// heldApprovals are the agent's calls held for approval of an operation on
// the workspace ws (a ws_ tool naming it, or naming none while ws is the
// agent's one open workspace).
func (m *Module) heldApprovals(all []domain.Agent, ws domain.Agent) []heldCall {
	var parent *domain.Agent
	open := 0
	for i := range all {
		a := &all[i]
		if a.ID == ws.ParentID {
			parent = a
		}
		if a.ParentID == ws.ParentID && a.Status != domain.AgentClosed && a.ID != ws.ID {
			if _, def, _, _ := domain.ParseDefinitionURN(a.DefinitionURN); def == Definition {
				open++
			}
		}
	}
	if parent == nil {
		return nil
	}
	held, ok := domain.HeldOf(parent.State)
	if !ok {
		return nil
	}
	var out []heldCall
	for _, c := range held.Calls {
		if c.Reason != domain.HoldApproval || !strings.HasPrefix(c.Tool, ToolPrefix) {
			continue
		}
		var args struct {
			Workspace string `json:"workspace"`
		}
		_ = json.Unmarshal(c.Arguments, &args)
		if args.Workspace == ws.Name || args.Workspace == ws.ID || (args.Workspace == "" && open == 0) {
			out = append(out, heldCall{agent: parent.ID, call: c})
		}
	}
	return out
}

type heldCall struct {
	agent string
	call  domain.HeldCall
}

// keepHeldAwake gives a workspace a turn when it is half way to its idle
// close while a call waits for a person's approval of an operation on it:
// a workspace is a child, closed after lifetime.idle without a turn, and
// the approval may take longer. It asks the kernel nothing new: the turn is
// the process notice the workspace already takes, and the idle rule counts
// from the workspace's last turn.
func (m *Module) keepHeldAwake(ctx context.Context) {
	if m.d.Post == nil || m.d.Actors == nil {
		return
	}
	now := m.d.Clock.Now()
	type due struct {
		ws string
		h  heldOn
	}
	var dues []due
	m.amu.Lock()
	for ws, calls := range m.holds {
		for _, h := range calls {
			if !now.Before(h.checkAt) {
				dues = append(dues, due{ws, *h})
			}
		}
	}
	m.amu.Unlock()
	for _, d := range dues {
		next := m.keepOne(ctx, now, d.ws, d.h)
		m.amu.Lock()
		if next.IsZero() {
			delete(m.holds[d.ws], d.h.callID)
			if len(m.holds[d.ws]) == 0 {
				delete(m.holds, d.ws)
			}
		} else if h := m.holds[d.ws][d.h.callID]; h != nil {
			h.checkAt = next
		}
		m.amu.Unlock()
	}
}

// keepOne looks at one hold; the time to look again, zero when the hold is
// over (answered, timed out or the workspace is closed).
func (m *Module) keepOne(ctx context.Context, now time.Time, wsID string, h heldOn) time.Time {
	all, err := m.d.Actors.ListAgents(ctx, h.session.ID)
	if err != nil {
		return now.Add(time.Minute) // not read: look again
	}
	var ws domain.Agent
	for _, a := range all {
		if a.ID == wsID {
			ws = a
		}
	}
	if ws.ID == "" || ws.Status == domain.AgentClosed || ws.Status == domain.AgentClosing {
		return time.Time{}
	}
	still := false
	for _, c := range m.heldApprovals(all, ws) {
		still = still || c.call.CallID == h.callID
	}
	if !still {
		return time.Time{}
	}
	idle := ws.Idle.D()
	if idle <= 0 {
		return time.Time{} // never idle
	}
	since := ws.CreatedAt
	if ws.LastTurnAt != nil {
		since = *ws.LastTurnAt
	}
	if half := since.Add(idle / 2); half.After(now) {
		return half
	}
	if _, _, err := m.d.Post.Post(ctx, h.session, wsID, mustJSON(map[string]any{"kind": host.NoticeKind})); err != nil {
		m.d.Logger.WarnContext(ctx, "coding: a workspace with a held call could not be kept from idling",
			slog.String("workspace", wsID), slog.Any("error", err))
		return now.Add(time.Minute)
	}
	return now.Add(idle / 2)
}

// settleHeld refuses every call held for a person's approval of an operation
// on w, at the workspace's close: nobody may approve what can no longer be
// done.
func (m *Module) settleHeld(ctx context.Context, w Workspace, reason string) {
	m.amu.Lock()
	delete(m.holds, w.Actor)
	m.amu.Unlock()
	if m.d.Answer == nil || m.d.Actors == nil {
		return
	}
	all, err := m.d.Actors.ListAgents(ctx, w.Session)
	if err != nil {
		m.d.Logger.WarnContext(ctx, "coding: the calls held on a closed workspace could not be read",
			slog.String("workspace", w.Actor), slog.Any("error", err))
		return
	}
	var ws domain.Agent
	for _, a := range all {
		if a.ID == w.Actor {
			ws = a
		}
	}
	if ws.ID == "" {
		return
	}
	no := false
	for _, c := range m.heldApprovals(all, ws) {
		note := CodeWorkspaceClosed + ": the workspace " + w.Actor + " was closed (" + reason + ") before this could run, so it was refused; nothing was done. Open a workspace and make the change again."
		err := m.d.Answer.Answer(ctx, refOf(w), c.agent, domain.AnswerInput{CallID: c.call.CallID, Approved: &no, Note: note})
		if err != nil && !domain.HasCode(err, domain.CodeNoPendingCall) {
			m.d.Logger.WarnContext(ctx, "coding: a call held on a closed workspace was not refused",
				slog.String("workspace", w.Actor), slog.String("call", c.call.CallID), slog.Any("error", err))
		}
	}
}
