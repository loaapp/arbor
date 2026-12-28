package arbor_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/usecase"
)

// heldPushNode is a coding node whose agent writes a file, commits it and
// pushes: the push is held for a person's approval.
func heldPushNode(t *testing.T) (n *arbortest.Node, sid, remote string) {
	t.Helper()
	n, app, remote := codingNode(t, func(req model.Request) scripted.Reply {
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_write"):
			return scripted.Calls(scripted.Call{Name: "ws_write", Args: map[string]any{"path": "notes.txt", "content": "hello\n"}})
		case !scripted.CalledSinceUser(req, "ws_commit"):
			return scripted.Calls(scripted.Call{Name: "ws_commit", Args: map[string]any{"message": "add notes"}})
		case !scripted.CalledSinceUser(req, "ws_push"):
			return scripted.Calls(scripted.Call{Name: "ws_push", Args: map[string]any{}})
		}
		return scripted.Text("pushed")
	})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	n.Say(ses.Session.ID, "fixer", "push the notes", cust)
	return n, ses.Session.ID, remote
}

// heldCall is the session's one waiting call, once the agent asked for it.
func heldCall(t *testing.T, n *arbortest.Node, sid string) usecase.WaitingCall {
	t.Helper()
	var held usecase.WaitingCall
	n.WaitLedger(sid, func(usecase.ReadLedgerResult) bool {
		calls, err := arbortest.Call0(arbortest.ServiceCaller.Context(n.Ctx), n.App.ListCalls.Coord, sid, n.App.ListCalls.Do)
		if err != nil {
			return false
		}
		for _, c := range calls {
			if c.Call.Reason == domain.HoldApproval {
				held = c
				return true
			}
		}
		return false
	})
	return held
}

func answerHeld(t *testing.T, n *arbortest.Node, sid, agent string, payload map[string]any) {
	t.Helper()
	payload["subtype"] = domain.ClientEventCallAnswer
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	_, err = arbortest.CallAs(arbortest.ServiceCaller.Context(n.Ctx), n.App.PostMessage.Coord, sid, "", n.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: agent, Kind: domain.KindClientEvent, Payload: raw})
	require.NoError(t, err)
}

// A workspace is a child, closed as idle DefaultChildIdle after its last turn:
// not while a push on it waits for a person (the issue's 17 minutes of 60).
// The clock moves in steps with the module's watch and the kernel's sweep
// between, as a node's own loops run.
func TestAWorkspaceWithAHeldPushIsNotClosedAsIdleAndTheApprovedPushHappens(t *testing.T) {
	n, sid, remote := heldPushNode(t)
	held := heldCall(t, n, sid)
	require.Equal(t, "ws_push", held.Call.Tool)
	require.Equal(t, domain.HoldApproval, held.Call.Reason)
	require.True(t, held.Call.ExpiresAt.Sub(held.Call.RequestedAt) > domain.DefaultChildIdle+2*time.Minute, "the approval outlasts the idle time")

	for waited := time.Duration(0); waited < domain.DefaultChildIdle+2*time.Minute; waited += time.Minute {
		n.Clock.Advance(time.Minute)
		require.NoError(t, n.App.Coding.Watch(n.Ctx))
		n.WaitAtRest(sid)
		n.App.Node.Sweep()
		n.WaitAtRest(sid)
	}
	require.True(t, n.Clock.Now().Before(held.Call.ExpiresAt), "the approval has not timed out")

	r := n.Ledger(sid)
	for _, a := range r.Agents {
		if strings.Contains(a.DefinitionURN, ":workspace:") {
			assert.NotEqual(t, domain.AgentClosed, a.Status, "the workspace is open while its push waits: %s", arbortest.Dump(r))
		}
	}
	answerHeld(t, n, sid, held.AgentID, map[string]any{"call_id": held.Call.CallID, "approved": true})
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return strings.Contains(arbortest.Dump(r), "pushed") })

	branches := codingGit(t, remote, "for-each-ref", "--format=%(refname)", "refs/heads/arbor")
	assert.Contains(t, branches, "/repo", "the approved push reached the remote: %s", arbortest.Dump(r))
}

// The backstop: a workspace closed while a call waits for a person's approval
// of an operation on it refuses the call at the close, with a code that says
// the workspace closed. Nobody can approve a push that cannot happen.
func TestAClosedWorkspaceRefusesTheCallsHeldOnIt(t *testing.T) {
	n, sid, remote := heldPushNode(t)
	held := heldCall(t, n, sid)
	require.Equal(t, "ws_push", held.Call.Tool)

	rows, err := n.App.Coding.Store().List(n.Ctx, sid)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	_, err = n.App.Coding.Close(n.Ctx, rows[0].Actor, "the test closed it")
	require.NoError(t, err)

	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(toolOutputs(n.Model.Requests())["ws_push"]) > 0 })
	outs := toolOutputs(n.Model.Requests())["ws_push"]
	require.Len(t, outs, 1, arbortest.Dump(r))
	assert.Contains(t, outs[0], codingmod.CodeWorkspaceClosed)
	assert.NotContains(t, codingGit(t, remote, "for-each-ref", "refs/heads/arbor"), "/repo", "nothing was pushed")

	// the call is settled: nobody can approve it now. The model has the denial
	// while the agent's turn is still open; the held call leaves its state when
	// that turn commits, so wait on that through the ledger.
	var waiting []usecase.WaitingCall
	n.WaitLedger(sid, func(usecase.ReadLedgerResult) bool {
		calls, err := arbortest.Call0(arbortest.ServiceCaller.Context(n.Ctx), n.App.ListCalls.Coord, sid, n.App.ListCalls.Do)
		if err != nil {
			return false
		}
		waiting = nil
		for _, c := range calls {
			if c.Call.Reason == domain.HoldApproval {
				waiting = append(waiting, c)
			}
		}
		return len(waiting) == 0
	})
	assert.Empty(t, waiting, "no approval waits")
}
