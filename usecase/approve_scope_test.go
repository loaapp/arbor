package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// sessions:approve (docs/2026-10-04-design-access.md, model.md §4.1): a caller whose
// identity on this request lacks it uses sessions and never answers an
// approval, at either door of PostMessage (a client_event of subtype
// call_answer, or the older approval), whoever it is: an unaddressed
// approval's anyone, an addressee, an operator. A client call and external
// work are asked nothing new. The refusal is auth.forbidden saying so.

// without is id as a caller whose sign-in lacks sessions:approve: a software
// agent, or a weaker sign-in.
func without(id domain.Identity) domain.Identity {
	out := id
	out.Scopes = nil
	for _, s := range id.Scopes {
		if s != domain.ScopeSessionsApprove {
			out.Scopes = append(out.Scopes, s)
		}
	}
	return out
}

func requireApproveRefusal(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	de := domain.As(err)
	require.NotNil(t, de)
	assert.Equal(t, domain.CodeForbidden, de.Code)
	assert.Contains(t, de.Reason, "may not answer approvals")
	assert.Contains(t, de.Details, domain.Detail{Field: "scope", Code: domain.CodeApproveScope, Message: "the scope an answer to an approval asks", Value: domain.ScopeSessionsApprove})
}

// An unaddressed approval, anyone's who may post: a caller without the scope
// is refused at both doors, the call stays held, and a caller with it answers.
func TestApproveScope_AnUnaddressedApprovalIsRefusedWithoutTheScope(t *testing.T) {
	e := newEnv(t)
	agent := without(domain.Identity{Subject: "bot-1", Audience: domain.AudienceCustomer, Scopes: []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsApprove}})
	created := e.createCare(t, agent) // the agent opens its own session
	one := created.Roots["one"]
	e.bootAgent(t, one)
	e.holdCalls(t, one, domain.HeldCall{CallID: "c1", Tool: "ws_push", Reason: domain.HoldApproval})

	post := func(id domain.Identity, payload string) error {
		_, err := call(as(id), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent, Payload: json.RawMessage(payload)})
		return err
	}
	requireApproveRefusal(t, post(agent, `{"subtype":"call_answer","call_id":"c1","approved":true}`))
	requireApproveRefusal(t, post(agent, `{"subtype":"approval","call_id":"c1","approved":true}`))
	assert.Empty(t, e.dueFor(t, one), "nothing landed")
	a, err := e.coord.GetAgent(context.Background(), one)
	require.NoError(t, err)
	require.Len(t, domain.Shown(a).Held, 1, "the call stays held")

	// the same subject, signed in with the scope, may; the agent's own row
	// (it is the session's creator) is no say in it
	approver := agent
	approver.Scopes = append(append([]string(nil), agent.Scopes...), domain.ScopeSessionsApprove)
	require.NoError(t, post(approver, `{"subtype":"call_answer","call_id":"c1","approved":true}`))
	assert.Len(t, e.dueFor(t, one), 1)
}

// Operators are asked too, and an addressee is asked beside the addressee
// rule: an operator without the scope, the host in the seat an approval is
// addressed to by id or by role, and the service via the API all refuse; each
// with the scope is accepted as before. Two identities of one subject, one
// with the scope and one without: only the first may answer.
func TestApproveScope_IsAskedBesideTheAddresseeRuleOfOperatorsToo(t *testing.T) {
	d := newOffice(t)
	post := usecase.PostMessage{Coord: d.coord, Clock: d.clock, IDs: d.ids}
	answer := func(id domain.Identity, callID string) error {
		c, err := usecase.Callers{Coord: d.coord}.Session(as(id), d.sid)
		require.NoError(t, err)
		_, err = post.Do(as(id), c, usecase.PostMessageCmd{AgentID: d.front, Kind: domain.KindClientEvent,
			Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"` + callID + `","approved":true}`)})
		return err
	}
	for _, callID := range []string{"appr-none", "appr-pt", "appr-role", "appr-ops"} {
		requireApproveRefusal(t, answer(without(officeHost), callID))
		requireApproveRefusal(t, answer(without(employee), callID))
		requireApproveRefusal(t, answer(without(service), callID))
		a, err := d.coord.GetAgent(context.Background(), d.front)
		require.NoError(t, err)
		assert.Len(t, domain.Shown(a).Held, len(officeCalls(d.host)), "every call stays held")
	}
	assert.Empty(t, d.dueFor(t, d.front), "nothing landed")

	// the addressee rule still stands for one who holds the scope
	assert.True(t, domain.HasCode(answer(officeGuest, "appr-pt"), "auth.forbidden"), "the guest is not the host")
	require.NoError(t, answer(officeHost, "appr-pt"), "the host with the scope answers the approval addressed to it")
	require.NoError(t, answer(officeHost, "appr-role"))
	require.NoError(t, answer(employee, "appr-ops"))
	require.NoError(t, answer(service, "appr-none"))
	assert.Len(t, d.dueFor(t, d.front), 4)

	// a client call and external work are asked nothing new
	clientNo := answerWith(t, d, post, without(officeHost), d.front, `{"subtype":"call_answer","call_id":"client-pt","result":{"slot":"fri"}}`)
	require.NoError(t, clientNo, "a client call takes a caller without the scope")
	extNo := answerWith(t, d, post, without(employee), d.front, `{"subtype":"call_answer","call_id":"external","result":{"url":"x"}}`)
	require.NoError(t, extNo, "external work takes an operator without the scope")
}

func answerWith(t *testing.T, d *officeEnv, post usecase.PostMessage, id domain.Identity, agent, payload string) error {
	t.Helper()
	c, err := usecase.Callers{Coord: d.coord}.Session(as(id), d.sid)
	require.NoError(t, err)
	_, err = post.Do(as(id), c, usecase.PostMessageCmd{AgentID: agent, Kind: domain.KindClientEvent, Payload: json.RawMessage(payload)})
	return err
}

// The scope is the identity's on this request, never the participant row's:
// the host's row (refreshed by its posts) may carry it while this sign-in
// does not.
func TestApproveScope_IsTheRequestsNotTheStoredRows(t *testing.T) {
	d := newOffice(t)
	row, ok := domain.PresentParticipant(*officeSession(t, d), officeHost.Subject)
	require.True(t, ok)
	// seat the host's row with the scope, as an earlier approving sign-in left it
	_, err := d.coord.IdentifyParticipant(context.Background(), d.sid, row.ID, row.Subject, row.Audience, officeHost.Scopes, d.clock.Now())
	require.NoError(t, err)
	post := usecase.PostMessage{Coord: d.coord, Clock: d.clock, IDs: d.ids}
	requireApproveRefusal(t, answerWith(t, d, post, without(officeHost), d.front, `{"subtype":"call_answer","call_id":"appr-pt","approved":true}`))
	require.NoError(t, answerWith(t, d, post, officeHost, d.front, `{"subtype":"call_answer","call_id":"appr-pt","approved":true}`))
}

func officeSession(t *testing.T, d *officeEnv) *domain.Session {
	t.Helper()
	s, err := d.coord.GetSession(context.Background(), d.sid)
	require.NoError(t, err)
	return &s
}

// The listing of waiting calls and the views say what the answer says: a
// caller without the scope is offered the client call and nothing of the
// approvals.
func TestApproveScope_TheListingAndTheViewsDoNotOfferTheApproval(t *testing.T) {
	d := newOffice(t)
	list := func(id domain.Identity) []string {
		c, err := usecase.Callers{Coord: d.coord}.Session(as(id), d.sid)
		require.NoError(t, err)
		calls, err := usecase.ListCalls{Coord: d.coord}.Do(as(id), c)
		require.NoError(t, err)
		var ids []string
		for _, w := range calls {
			if w.AgentID == d.front {
				ids = append(ids, w.Call.CallID)
			}
		}
		return ids
	}
	assert.Equal(t, []string{"appr-none", "appr-pt", "appr-role", "client-none", "client-pt"}, list(officeHost))
	assert.Equal(t, []string{"client-none", "client-pt"}, list(without(officeHost)), "the host without the scope: the client calls only")
	assert.Equal(t, []string{"appr-none", "appr-ops", "appr-pt", "appr-role", "client-none", "client-pt", "external"}, list(employee))
	assert.Equal(t, []string{"client-none", "client-pt", "external"}, list(without(employee)), "an operator without it: no approval")

	// the same question as the answer: every approval and its caller
	for _, hc := range officeCalls(d.host) {
		c, err := usecase.Callers{Coord: d.coord}.Session(as(without(employee)), d.sid)
		require.NoError(t, err)
		assert.Equal(t, hc.Reason != domain.HoldApproval, c.MayAnswer(hc), hc.CallID)
	}
}

// The environment's home says the same in its needs.
func TestApproveScope_TheHomeNeedsDoNotSayTheReaderMayAnswer(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	act := activityFixture(now)
	views := usecase.EnvViews{Apps: func(context.Context) ([]usecase.AppSummary, error) { return []usecase.AppSummary{{App: "care"}}, nil },
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) { return nil, nil }, Coord: act, Catalog: catmem.New(), Clock: fixedClock{now}}
	home, err := views.Home(domain.WithIdentity(context.Background(), without(employee)), usecase.DayQuery{})
	require.NoError(t, err)
	var held *usecase.SessionNeedIn
	for i := range home.NeedsMe {
		if home.NeedsMe[i].Kind == "held" {
			held = &home.NeedsMe[i]
		}
	}
	require.NotNil(t, held)
	assert.False(t, held.MayAnswer, "an operator without sessions:approve is not offered the approval")
}

// Arbor's own machinery answers as before: the relay as itself (a service
// identity holds every coarse scope), and for a participant's decision only
// when that participant's own sign-in, as the row kept it when they posted
// the decision, held sessions:approve: a decision from one who may not
// approve is no approval.
func TestApproveScope_TheRelayAnswersAsItselfAndForADeciderWhoMayApprove(t *testing.T) {
	e, s, root, kid, _, answer := childHoldEnv(t)
	ctx := context.Background()

	// for a decider with the scope: stamped as before
	decision := e.decide(t, s, root, "approve")
	require.NoError(t, answer.Do(ctx, usecase.ChildHoldAnswer{Session: s, Parent: root, Child: kid, CallID: "c1", Approved: true, Decision: decision, Batch: []string{decision}}))
	due := e.dueFor(t, kid)
	require.Len(t, due, 1)
	got, _ := domain.IsCallAnswer(due[0])
	assert.Equal(t, "cust-1", got.By)
	assert.Equal(t, usecase.RelaySubject, got.PostedBy)

	// as itself, with no decision: the relay is Arbor's own machinery
	e, s, root, kid, _, answer = childHoldEnv(t)
	require.NoError(t, answer.Do(ctx, usecase.ChildHoldAnswer{Session: s, Parent: root, Child: kid, CallID: "c1", Approved: true}))
	require.Len(t, e.dueFor(t, kid), 1)
}

func TestApproveScope_TheRelayRefusesADecisionByOneWhoMayNotApprove(t *testing.T) {
	e, s, root, kid, _, answer := childHoldEnv(t)
	// the participant now comes with a sign-in that lacks the scope, and
	// says "approve": its post refreshes the row to what it carries
	body, _ := json.Marshal(map[string]any{"text": "approve"})
	res, err := call(as(without(customer)), e.post.Coord, s, "", e.post.Do, usecase.PostMessageCmd{AgentID: root, Payload: body})
	require.NoError(t, err)
	err = answer.Do(context.Background(), usecase.ChildHoldAnswer{Session: s, Parent: root, Child: kid, CallID: "c1", Approved: true, Decision: res.MessageID, Batch: []string{res.MessageID}})
	requireApproveRefusal(t, err)
	assert.Empty(t, e.dueFor(t, kid), "the child's call stays held")
}
