package arbor_test

import (
	"fmt"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

const plantedApp = `import { agent, bundle } from '@arbor/sdk';

const narrator = agent('narrator', { instructions: 'You narrate.' }).wake('chat');

export default bundle({ app: 'planted', roots: [narrator], session: { exposed: [narrator] } });
`

// What a turn writes to the ephemeral store on a sealing node is sealed there
// (docs/2026-12-26-design-content-encryption.md §10, wave C8): the model's
// streamed text on the delta stream and the reply on the outbox stream hold no
// plaintext in the store as it was opened (what a Redis dump would be), and a
// reader through the node's store, the tail's, reads them opened.
func TestATurnsStreamsAreSealedInTheEphemeralStore(t *testing.T) {
	const plant = "PLANTED the duke's ledger is in the cellar"
	clock := ciphertest.NewClock(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	n := arbortest.New(t,
		arbortest.WithArborOptions(arbor.WithContentKeySource(ciphertest.NewFake(clock))),
		arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text(plant) }))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(plantedApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	root := n.Say(sid, "narrator", "tell me a secret", ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 1 })
	// The reply is in the ledger once the step commits; the pump appends its
	// outbox entry to the stream after that commit (runtime/pump.go deliver).
	// Rest is the condition that every entry bound for a stream was appended
	// and marked delivered, so the reads below never race the pump.
	n.WaitAtRest(sid)

	read := func(s domain.EphemeralStore, key domain.Key) []domain.Entry {
		b, err := s.ReadStreams(n.Ctx, []domain.StreamRead{{Key: key}}, 1000, false, n.Clock.Now())
		require.NoError(t, err, key.Name)
		if len(b) == 0 {
			return nil
		}
		return b[0].Entries
	}
	for _, key := range []domain.Key{domain.OutboxStreamKey(sid, root), domain.DeltaStreamKey(sid, root)} {
		rawEntries := read(n.App.Opened.Ephemeral, key)
		require.NotEmpty(t, rawEntries, "%s holds entries", key.Name)
		for _, e := range rawEntries {
			assert.NotContains(t, fmt.Sprint(e.Fields), "PLANTED", "%s: %v", key.Name, e.Fields)
		}
		var text string
		for _, e := range read(n.App.Stores.Ephemeral, key) {
			text += e.Fields["text"] + e.Fields["payload"]
		}
		assert.Contains(t, text, plant, "%s opens through the node's store", key.Name)
	}
	deltas := read(n.App.Opened.Ephemeral, domain.DeltaStreamKey(sid, root))
	for _, e := range deltas {
		if e.Fields["text"] != "" {
			assert.True(t, domain.IsSealed(e.Fields["text"]), "a streamed fragment is sealed: %v", e.Fields)
		}
	}
}
