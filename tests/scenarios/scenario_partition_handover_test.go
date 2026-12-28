package scenarios_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

const handoverApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { endsSession: true }).wake('voice').participants(['staff']).receive((ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    if (m.body.text === 'next') {
      ctx.endSession({ summary: 'handed on', successor: {} });
      ctx.emit('reply', { text: 'onward' });
      return;
    }
    ctx.emit('reply', { text: 'heard: ' + m.body.text });
  }
});

export default bundle({ app: 'handover', roots: [desk],
  session: { roles: { staff: { max: 4, principal: true } }, partition: { by: 'room', mode: 'one', from: 'identity.partition' }, exposed: [desk] },
  inputs: { room: 'string' } });
`

// closingAfterLookup closes the session the partition's post resolved,
// once, the moment it is resolved: between the partition's lookup and the
// insert (issue 49).
type closingAfterLookup struct {
	callers interface {
		Session(ctx context.Context, sessionID string) (domain.Caller, error)
	}
	closeIt func(sessionID string)
	once    sync.Once
}

func (c *closingAfterLookup) Session(ctx context.Context, sessionID string) (domain.Caller, error) {
	got, err := c.callers.Session(ctx, sessionID)
	c.once.Do(func() { c.closeIt(sessionID) })
	return got, err
}

// A post to a partition's address that meets its session as the session
// closes naming a successor goes on to the successor, once, on every
// store: the close is made to land between the lookup and the insert, and
// the post is answered exactly once under its key.
func scnPartitionPostMeetsAHandover(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(handoverApp)}})
	require.Equal(t, "handover", app)
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"staff": {domain.AdmitAudience(domain.AudienceEmployee)}}})
	scopes := []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
	ann := n.IdentityIn("a0", "ann", domain.AudienceEmployee, scopes...)

	cmd := func(text, key string) usecase.PostToPartitionCmd {
		return usecase.PostToPartitionCmd{App: "handover", Root: "desk", Partition: "a0", Payload: json.RawMessage(`{"text": "` + text + `"}`), Key: key}
	}
	first, err := n.App.PostToPartition.Do(ann.Context(n.Ctx), cmd("hello", "k-0"))
	require.NoError(t, err)

	post := n.App.PostToPartition
	post.Callers = &closingAfterLookup{callers: n.App.Callers, closeIt: func(sid string) {
		n.Say(sid, "desk", "next", ann)
		arbortest.SuccessorOf(t, n, sid)
	}}
	res, err := post.Do(ann.Context(n.Ctx), cmd("mid-handover", "k-1"))
	require.NoError(t, err, "the post addressed the partition, which is not closing")
	assert.NotEqual(t, first.Session.ID, res.Session.ID)
	assert.Equal(t, first.Session.ID, res.Session.Predecessor, "it landed in the successor")

	r := n.WaitLedger(res.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, res.AgentID)) >= 1 })
	assert.Equal(t, []string{"heard: mid-handover"}, arbortest.Replies(r, res.AgentID))

	// the same keyed post again is the same message, answered once
	again, err := n.App.PostToPartition.Do(ann.Context(n.Ctx), cmd("mid-handover", "k-1"))
	require.NoError(t, err)
	assert.Equal(t, res.Session.ID, again.Session.ID)
	assert.Equal(t, res.Posted.Seq, again.Posted.Seq)
	r = n.WaitQuiet(res.Session.ID)
	assert.Equal(t, []string{"heard: mid-handover"}, arbortest.Replies(r, res.AgentID))
}
