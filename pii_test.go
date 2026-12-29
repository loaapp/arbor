package arbor_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
	"github.com/loaapp/arbor/domain/piitest"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// A bundle with a label, a keyed root and a memory module: every control
// field the detector guards has a way in.
const piiApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'Keep things.' }).wake('chat');

export default bundle({
  app: 'piidesk',
  roots: [desk],
  session: { exposed: [desk] },
  labels: { ticket: { type: 'string' } },
  uses: { memory: { scopes: ['session/all', 'app/all'] } },
});
`

const piiPlant = "ann.lee@example.com"

// piiNode is a node that seals its content (a detector's flagged values are
// stored sealed, so a node that seals nothing refuses to have one) with the
// options given.
func piiNode(t *testing.T, opts ...arbortest.Option) (*arbortest.Node, string, context.Context) {
	t.Helper()
	clock := ciphertest.NewClock(time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC))
	opts = append([]arbortest.Option{arbortest.WithArborOptions(arbor.WithContentKeySource(ciphertest.NewFake(clock)))}, opts...)
	n := arbortest.New(t, opts...)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(piiApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
	return n, app, domain.WithIdentity(n.Ctx, arbortest.Service)
}

// atRest is every session and agent row as the stores hold them, beneath the
// codec: what a dump of the database would show.
func atRest(t *testing.T, n *arbortest.Node, ctx context.Context, app string) string {
	t.Helper()
	var sb strings.Builder
	ss, err := n.App.Opened.Coord.FindSessions(ctx, domain.SessionFilter{App: app, Status: domain.SessionStatusAll, Limit: 1000})
	require.NoError(t, err)
	for _, s := range ss {
		fmt.Fprintf(&sb, "%+v %v %v|", s, s.Labels, s.LabelSealed)
		ags, err := n.App.Opened.Coord.ListAgents(ctx, s.ID)
		require.NoError(t, err)
		for _, a := range ags {
			fmt.Fprintf(&sb, "%s|%s|%s;", a.Name, a.InstanceKey, a.InstanceKeySealed)
		}
	}
	return sb.String()
}

func sessionCount(t *testing.T, n *arbortest.Node, ctx context.Context, app string) int {
	t.Helper()
	ss, err := n.App.Stores.Coord.FindSessions(ctx, domain.SessionFilter{App: app})
	require.NoError(t, err)
	return len(ss)
}

func TestAFlaggedExternalIDAndLabelAreSealedFoundByDigestAndNeverAtRest(t *testing.T) {
	m := piitest.NewMemory()
	n, app, ctx := piiNode(t, arbortest.WithArborOptions(arbor.WithPIIDetector(m)))

	first, err := n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, ExternalID: piiPlant, Labels: map[string]string{"ticket": "for " + piiPlant}})
	require.NoError(t, err)
	assert.Equal(t, piiPlant, first.Session.ExternalID)
	assert.Equal(t, "for "+piiPlant, first.Session.Labels["ticket"])

	// the opener's idempotent lookup: the same text is the same session
	again, err := n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, ExternalID: piiPlant, Labels: map[string]string{"ticket": "for " + piiPlant}})
	require.NoError(t, err)
	assert.Equal(t, first.Session.ID, again.Session.ID, "a retried open finds the session by the digest of its id")
	assert.Equal(t, 1, sessionCount(t, n, ctx, app))

	// the labels' filter matches the flagged value by its digest
	found, err := n.App.Stores.Coord.FindSessions(ctx, domain.SessionFilter{App: app, Labels: map[string]string{"ticket": "for " + piiPlant}})
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, "for "+piiPlant, found[0].Labels["ticket"])

	// nothing at rest holds the text
	assert.NotContains(t, atRest(t, n, ctx, app), "ann.lee")
	rawRow, err := n.App.Opened.Coord.GetSession(ctx, first.Session.ID)
	require.NoError(t, err)
	assert.True(t, domain.IsPIIForm(rawRow.ExternalID))
	assert.True(t, domain.IsPIIForm(rawRow.Labels["ticket"]))

	// a value that is not flagged is stored as it was written
	clear, err := n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, ExternalID: "order-1042", Labels: map[string]string{"ticket": "T-1"}})
	require.NoError(t, err)
	rawClear, err := n.App.Opened.Coord.GetSession(ctx, clear.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, "order-1042", rawClear.ExternalID)
	assert.Equal(t, "T-1", rawClear.Labels["ticket"])
}

func TestADetectorThatIsDownFailsTheOpenRetryablyAndWritesNothing(t *testing.T) {
	m := piitest.NewMemory()
	n, app, ctx := piiNode(t, arbortest.WithArborOptions(arbor.WithPIIDetector(m)))
	m.SetDown(true)
	_, err := n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, ExternalID: "order-1042"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePIIDetectorUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	assert.Zero(t, sessionCount(t, n, ctx, app), "a value is never written because the detector was away")

	m.SetDown(false)
	_, err = n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, ExternalID: "order-1042"})
	require.NoError(t, err)
}

func TestWithNoDetectorNothingIsAsked(t *testing.T) {
	n, app, ctx := piiNode(t)
	assert.True(t, domain.IsNoPII(n.App.PII))
	res, err := n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, ExternalID: piiPlant})
	require.NoError(t, err, "the default flags nothing, so a control field stays as the author wrote it")
	assert.Equal(t, piiPlant, res.Session.ExternalID)
	raw, err := n.App.Opened.Coord.GetSession(ctx, res.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, piiPlant, raw.ExternalID)
}

func TestTheBuiltInDetectorIsAFlagAndOffByDefault(t *testing.T) {
	n, app, ctx := piiNode(t, arbortest.WithConfig(func(c *arbor.Config) { c.PIIDetector = arbor.PIIDetectorBuiltin }))
	card, err := n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, ExternalID: "4111 1111 1111 1111"})
	require.NoError(t, err)
	assert.Equal(t, "4111 1111 1111 1111", card.Session.ExternalID)
	assert.NotContains(t, atRest(t, n, ctx, app), "4111", "a card number by Luhn is sealed")
	other, err := n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, ExternalID: "4111 1111 1111 1112"})
	require.NoError(t, err)
	rawOther, err := n.App.Opened.Coord.GetSession(ctx, other.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, "4111 1111 1111 1112", rawOther.ExternalID, "a number that fails the checksum is a number")
}

func TestADetectorOnANodeThatSealsNothingIsRefusedAtBoot(t *testing.T) {
	_, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "plain", PIIDetector: arbor.PIIDetectorBuiltin})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Contains(t, err.Error(), "content encryption")
}

func TestAnUnknownPIIDetectorModeIsRefusedAtBoot(t *testing.T) {
	_, err := arbor.ParsePIIDetector("sometimes")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	for in, want := range map[string]string{"": "off", "off": "off", "builtin": "builtin"} {
		got, err := arbor.ParsePIIDetector(in)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}

func TestAMemoryNoteWhoseKeyIsFlaggedIsStoredUnderItsDigestAndReadBack(t *testing.T) {
	m := piitest.NewMemory()
	n, app, ctx := piiNode(t, arbortest.WithArborOptions(arbor.WithPIIDetector(m)))
	res, err := n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app})
	require.NoError(t, err)
	ops := n.Identity("ops", domain.AudienceService)

	do := func(method, key, body string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+"/v1/apps/"+app+"/m/memory/notes/"+key+"?session="+res.Session.ID, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+ops.Token)
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	status, body := do(http.MethodPut, piiPlant, `{"text":"prefers tea","scope":"session/all"}`)
	assert.Less(t, status, 300, body)
	status, body = do(http.MethodGet, piiPlant, "")
	assert.Less(t, status, 300, body)
	assert.Contains(t, body, "prefers tea")
	assert.Contains(t, body, piiPlant, "the node's reader gets the key back")
	status, body = do(http.MethodPut, piiPlant, `{"text":"prefers coffee","scope":"session/all"}`)
	assert.Less(t, status, 300, body)
	assert.Contains(t, body, `"version":2`, "the same text is the same key: %s", body)
}

func TestAnInstanceKeyTheCallerChoseIsSealedWhenFlaggedAndOpenedOnce(t *testing.T) {
	m := piitest.NewMemory()
	clock := ciphertest.NewClock(time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC))
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithPIIDetector(m), arbor.WithContentKeySource(ciphertest.NewFake(clock))))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(ticketsAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer")}}})
	ana := n.Identity("ana", "customer")
	sid := n.OpenAs(ana, app, nil).Session.ID
	open := func(body string) (int, string) {
		return a2aRequest(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/latest/roots/ticket/instances", ana.Token, body, nil)
	}
	code, first := open(`{"session":"` + sid + `","key":"` + piiPlant + `"}`)
	assert.Equal(t, http.StatusCreated, code, first)
	assert.NotContains(t, first, "pii1.", "the caller is told the key it gave")
	code, second := open(`{"session":"` + sid + `","key":"` + piiPlant + `"}`)
	assert.Less(t, code, 300, second)
	var a, b struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(first), &a))
	require.NoError(t, json.Unmarshal([]byte(second), &b))
	if a.ID != "" {
		assert.Equal(t, a.ID, b.ID, "one instance for one key")
	}
	ctx := domain.WithIdentity(n.Ctx, arbortest.Service)
	assert.NotContains(t, atRest(t, n, ctx, app), "ann.lee", "no row holds the key")
	assert.Contains(t, atRest(t, n, ctx, app), "pii1.")
	code, body := open(`{"session":"` + sid + `","key":"order-17"}`)
	assert.Equal(t, http.StatusCreated, code, body)
	assert.Contains(t, atRest(t, n, ctx, app), "ticket[order-17]", "a key that is not flagged stays clear")
}

// What the detector found is in no log, span or metric, and the label's
// digest form is what a span carries.
func TestWhatTheDetectorFindsIsNeverInTelemetry(t *testing.T) {
	const plant = "PLANTED.ann.lee@example.com"
	n, app, ctx := piiNode(t, arbortest.WithArborOptions(arbor.WithPIIDetector(piitest.NewMemory())))
	svc := n.Identity("svc", domain.AudienceService)
	res, err := n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, ExternalID: plant, Labels: map[string]string{"ticket": plant}})
	require.NoError(t, err)
	sid := res.Session.ID
	// a turn stamps the session's labels on its span: the digest form of a flagged one
	root := n.Say(sid, "desk", "hello", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) >= 1 })
	require.NoError(t, n.App.Telemetry.ForceFlush(context.Background()))
	st := n.App.Telemetry.Store()
	spans, logs := st.Spans(telemetry.Query{}), st.Logs(telemetry.Query{})
	require.NotEmpty(t, spans)
	stamped := false
	for _, s := range spans {
		stamped = stamped || strings.Contains(fmt.Sprintf("%+v", s), "session.label.ticket")
	}
	assert.True(t, stamped, "a span carries the label, as its digest form")
	for _, s := range spans {
		assert.NotContains(t, fmt.Sprintf("%+v", s), "PLANTED", "span %s", s.Name)
	}
	for _, l := range logs {
		assert.NotContains(t, fmt.Sprintf("%+v", l), "PLANTED", "log %q", l.Body)
	}
	for _, m := range n.App.Telemetry.MetricStore().Latest() {
		assert.NotContains(t, fmt.Sprintf("%+v", m), "PLANTED", "metric %s", m.Name)
	}
}
