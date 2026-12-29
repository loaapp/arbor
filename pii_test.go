package arbor_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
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

func piiNode(t *testing.T, opts ...arbortest.Option) (*arbortest.Node, string, context.Context) {
	t.Helper()
	n := arbortest.New(t, opts...)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(piiApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
	return n, app, domain.WithIdentity(n.Ctx, arbortest.Service)
}

func sessionCount(t *testing.T, n *arbortest.Node, ctx context.Context, app string) int {
	t.Helper()
	ss, err := n.App.Stores.Coord.FindSessions(ctx, domain.SessionFilter{App: app})
	require.NoError(t, err)
	return len(ss)
}

func TestAnOpenWithPersonalDataInAControlFieldIsRefusedWritingNothing(t *testing.T) {
	m := piitest.NewMemory()
	n, app, ctx := piiNode(t, arbortest.WithArborOptions(arbor.WithPIIDetector(m)))

	cases := []struct {
		name string
		cmd  usecase.CreateSessionCmd
		hit  string
	}{
		{"external id", usecase.CreateSessionCmd{App: app, ExternalID: piiPlant}, "external_id"},
		{"label", usecase.CreateSessionCmd{App: app, Labels: map[string]string{"ticket": "for " + piiPlant}}, "labels.ticket"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := n.App.CreateSession.Do(ctx, c.cmd)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, domain.CodePIIFound), "%v", err)
			de := domain.As(err)
			require.NotNil(t, de)
			require.Len(t, de.Details, 1)
			assert.Equal(t, c.hit, de.Details[0].Field)
			assert.NotContains(t, err.Error(), piiPlant)
			assert.NotContains(t, de.Details[0].Message, "example.com")
		})
	}
	assert.Zero(t, sessionCount(t, n, ctx, app), "a refused open wrote no session")

	// the same call without it opens
	res, err := n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, ExternalID: "order-1042", Labels: map[string]string{"ticket": "T-1"}})
	require.NoError(t, err)
	assert.Equal(t, "order-1042", res.Session.ExternalID)
	assert.Equal(t, "T-1", res.Session.Labels["ticket"])
	assert.Equal(t, 1, sessionCount(t, n, ctx, app))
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
}

func TestTheBuiltInDetectorIsAFlagAndOffByDefault(t *testing.T) {
	n, app, ctx := piiNode(t, arbortest.WithConfig(func(c *arbor.Config) { c.PIIDetector = arbor.PIIDetectorBuiltin }))
	_, err := n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, ExternalID: piiPlant})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePIIFound))
	_, err = n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, ExternalID: "4111 1111 1111 1111"})
	assert.True(t, domain.HasCode(err, domain.CodePIIFound), "a card number by Luhn")
	_, err = n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, ExternalID: "4111 1111 1111 1112"})
	assert.NoError(t, err, "a number that fails the checksum is a number")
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

func TestAMemoryNoteWhoseKeyHoldsPersonalDataIsRefused(t *testing.T) {
	m := piitest.NewMemory()
	n, app, ctx := piiNode(t, arbortest.WithArborOptions(arbor.WithPIIDetector(m)))
	res, err := n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app})
	require.NoError(t, err)
	ops := n.Identity("ops", domain.AudienceService)

	put := func(key, text string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(n.Ctx, http.MethodPut, n.URL()+"/v1/apps/"+app+"/m/memory/notes/"+key+"?session="+res.Session.ID,
			strings.NewReader(`{"text":"`+text+`","scope":"session/all"}`))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+ops.Token)
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	status, body := put("ann.lee@example.com", "a note body that may hold "+piiPlant)
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, domain.CodePIIFound)
	assert.NotContains(t, body, piiPlant, "the refusal names the kind, never the text")

	status, body = put("prefers-email", "a note body that may hold "+piiPlant)
	assert.Less(t, status, 300, "a body is sealed or its own business, never the detector's: %s", body)
}

func TestAnInstanceKeyTheCallerChoseIsAskedAboutAndAMintedOneIsNot(t *testing.T) {
	m := piitest.NewMemory()
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithPIIDetector(m)))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(ticketsAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer")}}})
	ana := n.Identity("ana", "customer")
	sid := n.OpenAs(ana, app, nil).Session.ID
	open := func(body string) (int, string) {
		return a2aRequest(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/latest/roots/ticket/instances", ana.Token, body, nil)
	}
	code, body := open(`{"session":"` + sid + `","key":"` + piiPlant + `"}`)
	assert.Equal(t, http.StatusBadRequest, code, body)
	assert.Contains(t, body, domain.CodePIIFound)
	assert.NotContains(t, body, piiPlant)
	code, body = open(`{"session":"` + sid + `","key":"order-17"}`)
	assert.Equal(t, http.StatusCreated, code, body)
	before := m.Calls()
	code, body = open(`{"session":"` + sid + `"}`)
	assert.Equal(t, http.StatusCreated, code, body)
	assert.Equal(t, before, m.Calls(), "a key the node mints is not the caller's to have put personal data in")
	assert.Equal(t, []string{domain.PIIWhereInstanceKey, domain.PIIWhereInstanceKey}, m.Wheres()[len(m.Wheres())-2:])
}

// What the detector found is in no log, span or metric: a refused open is
// told the kinds and the counts and nothing of the text.
func TestWhatTheDetectorFindsIsNeverInTelemetry(t *testing.T) {
	const plant = "PLANTED.ann.lee@example.com"
	n, app, _ := piiNode(t, arbortest.WithArborOptions(arbor.WithPIIDetector(piitest.NewMemory())))
	svc := n.Identity("svc", domain.AudienceService)
	post := arbortest.HTTPPost(t, n, "/v1/apps/"+app+"/sessions", `{"external_id":"`+plant+`","labels":{"ticket":"`+plant+`"}}`, svc.Token)
	require.Equal(t, http.StatusBadRequest, post.Code, post.Body)
	assert.Contains(t, post.Body, domain.CodePIIFound)
	assert.NotContains(t, post.Body, "PLANTED")
	require.NoError(t, n.App.Telemetry.ForceFlush(context.Background()))
	st := n.App.Telemetry.Store()
	spans, logs := st.Spans(telemetry.Query{}), st.Logs(telemetry.Query{})
	require.NotEmpty(t, spans)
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
