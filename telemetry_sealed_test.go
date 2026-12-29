package arbor_test

import (
	"context"
	"fmt"
	"strings"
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
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// The telemetry rule of a node that seals content (docs/2026-12-26-design-
// content-encryption.md §14): spans, logs and metrics never carry sealed
// content's plaintext. A turn that says a planted sentence, answers with
// another and keeps a note of a third leaves none of them in the node's span,
// log or metric stores, in the default metadata mode.
func TestTelemetryCarriesNoSealedContent(t *testing.T) {
	const said, answered = "PLANTED-said the duke's ledger is in the cellar", "PLANTED-answered the cellar key is under the stair"
	clock := ciphertest.NewClock(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	n := arbortest.New(t,
		arbortest.WithArborOptions(arbor.WithCipher(secrets.CipherOver(ciphertest.NewFake(clock), clock))),
		arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text(answered) }))
	require.NotNil(t, n.App.Content)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(plantedApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	root := n.Say(sid, "narrator", said, ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 1 })
	arbortest.CloseAndWait(t, n, sid, arbortest.Caller{Identity: arbortest.Service})
	require.NoError(t, n.App.Telemetry.ForceFlush(context.Background()))

	st := n.App.Telemetry.Store()
	spans, logs := st.Spans(telemetry.Query{}), st.Logs(telemetry.Query{})
	require.NotEmpty(t, spans)
	require.NotEmpty(t, logs)
	for _, s := range spans {
		assert.NotContains(t, fmt.Sprintf("%+v", s), "PLANTED", "span %s", s.Name)
	}
	for _, l := range logs {
		assert.NotContains(t, fmt.Sprintf("%+v", l), "PLANTED", "log %q", l.Body)
	}
	series := n.App.Telemetry.MetricStore().Latest()
	require.NotEmpty(t, series)
	for _, m := range series {
		assert.NotContains(t, fmt.Sprintf("%+v", m), "PLANTED", "metric %s", m.Name)
	}
}

// A node that seals refuses the two flags that put a model call's prompt and
// reply in telemetry in clear, unless the operator says so; and then it warns.
func TestASealingNodeRefusesContentInTelemetryUnlessToldTo(t *testing.T) {
	clock := ciphertest.NewClock(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	boot := func(c arbor.Config) error {
		c.InMemory, c.Behavior, c.Secret, c.NodeID = true, "echo", "test", "tel"
		a, err := arbor.New(context.Background(), c, arbor.WithCipher(secrets.CipherOver(ciphertest.NewFake(clock), clock)))
		if err == nil {
			_ = a.Stores.Close(context.Background())
		}
		return err
	}
	for _, c := range []arbor.Config{{ExchangesOTel: "content"}, {TraceStoreContent: true}} {
		err := boot(c)
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
		assert.True(t, strings.Contains(err.Error(), "exchanges-otel-content-unprotected"), "%v", err)
		c.ExchangesOTelContentUnprotected = true
		assert.NoError(t, boot(c), "told to, it boots")
	}
	assert.NoError(t, boot(arbor.Config{ExchangesOTel: "metadata"}))
}
