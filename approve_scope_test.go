package arbor_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// sessions:approve through a whole node: the audience "agent" has an explicit
// --audience-scopes row that leaves it out, the audience "customer" has no row
// and keeps it, and one subject comes with both sign-ins. The task actor of an
// A2A app holds an approval addressed to the role the caller holds (the
// unaddressed one is the use case's test), and every door a caller
// has is tried: the call-answer route, a posted client_event of subtype
// call_answer and of the older approval, and the A2A binding's SendMessage.
// Each refuses the sign-in without the scope (403 and a detail naming the
// scope, an error in A2A) and leaves the call held; each takes the sign-in
// with it.

const approveScopeAppTS = `import { a2a, actor, agent, bundle } from '@arbor/sdk';
const desk = actor('desk', { state: {} }).participants(['customer']).receive(() => {});
const seat = agent('seat', { instructions: 'You wipe disks on request.' })
  .tool({ name: 'wipe', description: 'Wipes a disk.', params: { type: 'object' }, needsApproval: { to: { role: 'customer' } }, handler: () => ({ wiped: true }) })
  .a2aTask();
const c = a2a({ context: desk, task: seat });
export default bundle({ app: 'wipes', roots: [...c.roots], session: { roles: { customer: { max: 1, principal: true } }, exposed: [...c.exposed] } });
`

func approveScopeNode(t *testing.T) (n *arbortest.Node, app string, signedIn, withoutScope arbortest.Caller) {
	t.Helper()
	responder := func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, "wipe") {
			return scripted.Text("wiped")
		}
		return scripted.Calls(scripted.Call{Name: "wipe", Args: map[string]any{}})
	}
	n = arbortest.New(t, arbortest.WithResponder(responder), arbortest.WithConfig(func(c *arbor.Config) {
		c.AudienceScopes = map[domain.Audience][]string{"agent": {domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}}
	}))
	app = n.Publish(fstest.MapFS{"app.ts": {Data: []byte(approveScopeAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer"), domain.AdmitAudience("agent")}}})
	n.PutIngress(app, catalog.Ingress{Name: "agents", Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest}, Kind: catalog.IngressA2A, Public: true})
	// the same subject, two sign-ins
	signedIn = n.Identity("ana", "customer")
	withoutScope = n.Identity("ana", "agent")
	require.NotContains(t, withoutScope.Identity.Scopes, domain.ScopeSessionsApprove, "the explicit row leaves it out")
	require.Contains(t, signedIn.Identity.Scopes, domain.ScopeSessionsApprove, "an audience with no row keeps it")
	return n, app, signedIn, withoutScope
}

// sendNow is send that returns on the first transition: the node's turns run
// when the test kicks them, so a send that waits for the task would wait for
// nobody.
func sendNow(cl *a2aClient, params map[string]any) (a2aTask, *rpcErr) {
	cl.t.Helper()
	params["configuration"] = map[string]any{"returnImmediately": true}
	res, e := cl.call("SendMessage", params)
	if e != nil {
		return a2aTask{}, e
	}
	var out struct {
		Task *a2aTask `json:"task"`
	}
	require.NoError(cl.t, json.Unmarshal(res, &out), string(res))
	require.NotNil(cl.t, out.Task)
	return *out.Task, nil
}

// opened is the task a first message opens, once the node ran its turns to
// the approval.
func opened(t *testing.T, n *arbortest.Node, cl *a2aClient) a2aTask {
	t.Helper()
	task, e := sendNow(cl, a2aText("m1", "wipe the disk"))
	require.Nil(t, e)
	n.Kick()
	n.WaitLedger(task.ContextID, func(r usecase.ReadLedgerResult) bool {
		return arbortest.Quiet(r) && len(r.Agents) > 0 && hasApproval(r)
	})
	var got a2aTask
	cl.must("GetTask", map[string]any{"id": task.ID}, &got)
	require.Equal(t, "TASK_STATE_INPUT_REQUIRED", got.Status.State, "the task asks for an approval")
	return got
}

func hasApproval(r usecase.ReadLedgerResult) bool {
	for _, a := range r.Agents {
		for _, h := range domain.Shown(a).Held {
			if h.Reason == domain.HoldApproval {
				return true
			}
		}
	}
	return false
}

type approveCall struct {
	Calls []struct {
		AgentID string `json:"agent_id"`
		CallID  string `json:"call_id"`
		Reason  string `json:"reason"`
	} `json:"calls"`
}

func TestApproveScope_EveryDoorRefusesTheSignInWithoutIt(t *testing.T) {
	n, app, ana, bot := approveScopeNode(t)
	cl := newA2AClient(t, n, app, "agents", "desk", ana.Token)
	botCl := newA2AClient(t, n, app, "agents", "desk", bot.Token)

	task := opened(t, n, cl)
	sid := task.ContextID
	base := "/v1/apps/" + app + "/sessions/" + sid
	held := func(token string) approveCall {
		var out approveCall
		status, body := arbortest.HTTPGet(t, n, base+"/calls", token)
		require.Equal(t, http.StatusOK, status, body)
		require.NoError(t, json.Unmarshal([]byte(body), &out), body)
		return out
	}

	// the listing: the sign-in with the scope is offered the approval, the other is not
	offered := held(ana.Token)
	require.Len(t, offered.Calls, 1, "the approval is offered")
	assert.Equal(t, "approval", offered.Calls[0].Reason)
	assert.Empty(t, held(bot.Token).Calls, "the sign-in without sessions:approve is not offered it")
	agentID, callID := offered.Calls[0].AgentID, offered.Calls[0].CallID

	refused := func(p arbortest.Posted) {
		t.Helper()
		assert.Equal(t, http.StatusForbidden, p.Code, p.Body)
		assert.Contains(t, p.Body, `"code":"auth.forbidden"`)
		assert.Contains(t, p.Body, "may not answer approvals")
		assert.Contains(t, p.Body, domain.CodeApproveScope)
	}
	// door 1: the call-answer route
	refused(arbortest.HTTPPost(t, n, base+"/agents/"+agentID+"/calls/"+callID, `{"approved":true}`, bot.Token))
	// door 2: a posted client_event, in both its subtypes
	refused(arbortest.HTTPPost(t, n, base+"/agents/"+agentID+"/messages",
		`{"kind":"client_event","payload":{"subtype":"call_answer","call_id":"`+callID+`","approved":true}}`, bot.Token))
	refused(arbortest.HTTPPost(t, n, base+"/agents/"+agentID+"/messages",
		`{"kind":"client_event","payload":{"subtype":"approval","call_id":"`+callID+`","approved":true}}`, bot.Token))
	// door 3: the A2A binding
	ask := a2aText("m2", "approve", task.ContextID, task.ID)
	ask["configuration"] = map[string]any{"returnImmediately": true}
	status, body := botCl.post("SendMessage", ask, map[string]string{"A2A-Version": "1.0"})
	refused(arbortest.Posted{Code: status, Body: body}) // the A2A answer path is refused too

	var still a2aTask
	cl.must("GetTask", map[string]any{"id": task.ID}, &still)
	assert.Equal(t, "TASK_STATE_INPUT_REQUIRED", still.Status.State, "the task still waits")
	assert.Len(t, held(ana.Token).Calls, 1, "the call stays held")

	// the same subject, signed in with the scope, answers it
	_, e := sendNow(cl, a2aText("m3", "approve", task.ContextID, task.ID))
	require.Nil(t, e)
	n.Kick()
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return arbortest.Quiet(r) && !hasApproval(r) })
	cl.must("GetTask", map[string]any{"id": task.ID}, &still)
	assert.Equal(t, "TASK_STATE_COMPLETED", still.Status.State)
}

// The route and the posted event take the sign-in with the scope as before.
func TestApproveScope_TheRouteAndThePostedEventTakeTheSignInWithIt(t *testing.T) {
	for name, answer := range map[string]func(base, agentID, callID, token string) (string, string){
		"route": func(base, agentID, callID, token string) (string, string) {
			return base + "/agents/" + agentID + "/calls/" + callID, `{"approved":true}`
		},
		"call_answer event": func(base, agentID, callID, token string) (string, string) {
			return base + "/agents/" + agentID + "/messages", `{"kind":"client_event","payload":{"subtype":"call_answer","call_id":"` + callID + `","approved":true}}`
		},
		"approval event": func(base, agentID, callID, token string) (string, string) {
			return base + "/agents/" + agentID + "/messages", `{"kind":"client_event","payload":{"subtype":"approval","call_id":"` + callID + `","approved":true}}`
		},
	} {
		t.Run(name, func(t *testing.T) {
			n, app, ana, _ := approveScopeNode(t)
			cl := newA2AClient(t, n, app, "agents", "desk", ana.Token)
			task := opened(t, n, cl)
			base := "/v1/apps/" + app + "/sessions/" + task.ContextID
			status, body := arbortest.HTTPGet(t, n, base+"/calls", ana.Token)
			require.Equal(t, http.StatusOK, status, body)
			var calls approveCall
			require.NoError(t, json.Unmarshal([]byte(body), &calls))
			require.Len(t, calls.Calls, 1)
			path, payload := answer(base, calls.Calls[0].AgentID, calls.Calls[0].CallID, ana.Token)
			p := arbortest.HTTPPost(t, n, path, payload, ana.Token)
			assert.Equal(t, http.StatusAccepted, p.Code, p.Body)
		})
	}
}
