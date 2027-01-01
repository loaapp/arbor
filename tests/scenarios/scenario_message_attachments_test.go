package scenarios_test

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// refsDeskApp is a plain actor that accepts markdown and replies with the
// names and refs a user message carries.
const refsDeskApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { state: {} })
  .accepts({ types: ['text/markdown'], maxCount: 2 })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'refs: ' + (m.body.attachments ?? []).map((a) => a.name + '=' + a.ref).join(',') });
    }
  });

export default bundle({ app: 'refdesk', roots: [desk], session: { exposed: [desk] } });
`

// A user message that carries attachments (model.md §2.2): the caller
// stores a file in the session, posts a message naming its ref and the
// file's name, and a plain actor that declared .accepts() reads them in
// m.body.attachments; a ref the session does not hold, a type the actor does
// not accept and more than it takes are refused at the post and never reach
// the actor.
func scnUserMessageCarriesAttachments(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(refsDeskApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	ctx := ops.Context(n.Ctx)
	c, err := n.App.Callers.Session(ctx, sid)
	require.NoError(t, err)
	art, err := n.App.Blobs.Put(ctx, c, "text/markdown", []byte("# The brief"))
	require.NoError(t, err)
	root, err := n.App.Roots.OpenRoot(ctx, c, "desk", domain.ActionPost)
	require.NoError(t, err)
	post := func(refs ...string) error {
		var list []map[string]string
		for i, r := range refs {
			list = append(list, map[string]string{"ref": r, "name": "brief" + string(rune('1'+i)) + ".md"})
		}
		payload, _ := json.Marshal(map[string]any{"text": "read this", "attachments": list})
		_, err := n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: root.Agent.ID, Payload: payload})
		n.Kick()
		return err
	}

	err = post("art_nope")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), err)
	require.NoError(t, post(art.Ref))
	pic, err := n.App.Blobs.Put(ctx, c, "text/plain", []byte("plain"))
	require.NoError(t, err)
	err = post(pic.Ref)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeAttachments), "a type the actor does not accept: %v", err)
	err = post(art.Ref, art.Ref, art.Ref)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeAttachments), "more than it takes: %v", err)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root.Agent.ID)) == 1 })
	replies := arbortest.Replies(r, root.Agent.ID)
	assert.Equal(t, "refs: brief1.md="+art.Ref, replies[0], "the actor reads the refs; the refused post never reached it: %s", arbortest.Dump(r))
	assert.False(t, strings.Contains(arbortest.Dump(r), "art_nope"))
}
