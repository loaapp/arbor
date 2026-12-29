package coordtest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// piiValue is what the suite's detector flags and the suite looks for in
// every row of the store beneath the codec: it must be in none.
const (
	piiEmail = "ann@example.com"
	piiOther = "bob@example.org"
)

// PIIStores is what RunPII runs on: the kernel's store through the sealing
// codec with a PII detector that flags email addresses (what a node
// configured with a detector reads and writes through), and the store
// beneath the codec (what is at rest).
type PIIStores struct {
	Sealed domain.CoordinationStore
	Raw    domain.CoordinationStore
}

// RunPII is the contract of a flagged control field (docs/2026-12-26-design-
// content-encryption.md §14A, wave C11): an external id, a label's value
// and an instance key that the detector flags are stored as their digest
// form with the text sealed beside it, found and kept unique by the digest,
// and read back as the text; and no row beneath the codec holds the text.
// open makes a fresh pair for each scenario. It runs on every store.
func RunPII(t *testing.T, open func(t *testing.T) PIIStores) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, PIIStores){
		"AFlaggedExternalIDIsStoredAsItsDigestAndReadBack":     testPIIExternalID,
		"AFlaggedExternalIDIsUniquePerAppByItsDigest":          testPIIExternalIDUnique,
		"AFlaggedLabelIsStoredAsItsDigestAndFoundByIt":         testPIILabel,
		"AFlaggedLabelUpsertedByACommitIsStoredAsItsDigest":    testPIILabelCommit,
		"AFlaggedInstanceKeyIsOpenedOnceAndNamedByItsDigest":   testPIIInstanceKey,
		"AForkOfAFlaggedSessionKeepsTheSealedTexts":            testPIIFork,
		"AClearValueStaysClearAndAClearLookupFindsAClearValue": testPIIClear,
		"AValueSpelledAsADigestFormIsRefused":                  testPIIFormRefused,
	} {
		t.Run(name, func(t *testing.T) { fn(t, open(t)) })
	}
}

// dump is every text of the rows beneath the codec that could hold a
// control field: the session rows (listed by app), the agents and their
// names, as JSON.
func (p PIIStores) dump(t *testing.T, app string, sessions ...string) string {
	t.Helper()
	ctx := context.Background()
	var sb strings.Builder
	all, err := p.Raw.FindSessions(ctx, domain.SessionFilter{App: app, Status: domain.SessionStatusAll, Limit: 1000})
	require.NoError(t, err)
	for _, s := range all {
		b, _ := json.Marshal(s)
		sb.Write(b)
		sb.WriteString(s.ExternalID + s.ExternalSealed)
		for k, v := range s.Labels {
			sb.WriteString(k + "=" + v + ";")
		}
		for k, v := range s.LabelSealed {
			sb.WriteString(k + "=" + v + ";")
		}
		ags, err := p.Raw.ListAgents(ctx, s.ID)
		require.NoError(t, err)
		for _, a := range ags {
			sb.WriteString(a.Name + "|" + a.InstanceKey + "|" + a.InstanceKeySealed + "|" + a.Path + ";")
		}
	}
	return sb.String()
}

func (p PIIStores) noText(t *testing.T, app string, texts ...string) {
	t.Helper()
	d := p.dump(t, app)
	for _, x := range texts {
		assert.NotContains(t, d, x, "the text is in a row beneath the codec")
		assert.NotContains(t, d, strings.ToUpper(x))
	}
}

func piiSession(t *testing.T, s domain.Sessions, id string, mod func(*domain.Session)) forest {
	t.Helper()
	f := newForest(id)
	mod(&f.session)
	require.NoError(t, s.CreateSession(context.Background(), f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	return f
}

func testPIIExternalID(t *testing.T, p PIIStores) {
	ctx := context.Background()
	f := piiSession(t, p.Sealed, s1ID, func(s *domain.Session) { s.ExternalID = piiEmail })

	got, err := p.Sealed.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, piiEmail, got.ExternalID, "a read through the codec gives the text back")
	assert.Empty(t, got.ExternalSealed)

	raw, err := p.Raw.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.True(t, domain.IsPIIForm(raw.ExternalID), "the column holds the digest form: %q", raw.ExternalID)
	assert.True(t, domain.IsSealed(raw.ExternalSealed), "the text sits beside it, sealed")
	p.noText(t, "care", piiEmail)

	found, err := p.Sealed.FindSessions(ctx, domain.SessionFilter{App: "care", ExternalID: piiEmail})
	require.NoError(t, err)
	require.Len(t, found, 1, "the opener's idempotent lookup finds it by the text")
	assert.Equal(t, f.session.ID, found[0].ID)
	assert.Equal(t, piiEmail, found[0].ExternalID)
	none, err := p.Sealed.FindSessions(ctx, domain.SessionFilter{App: "care", ExternalID: piiOther})
	require.NoError(t, err)
	assert.Empty(t, none)
	tally, err := p.Sealed.TallySessions(ctx, domain.SessionFilter{App: "care", ExternalID: piiEmail, Now: T0()}, domain.TallyQuery{Counts: true})
	require.NoError(t, err)
	assert.Equal(t, 1, tally.Total)
}

func testPIIExternalIDUnique(t *testing.T, p PIIStores) {
	ctx := context.Background()
	piiSession(t, p.Sealed, s1ID, func(s *domain.Session) { s.ExternalID = piiEmail })
	f2 := newForest(s2ID)
	f2.session.ExternalID = piiEmail
	err := p.Sealed.CreateSession(ctx, f2.session, []domain.Agent{f2.one, f2.two}, []domain.Message{boot(f2, f2.one), boot(f2, f2.two)}, nil)
	require.Error(t, err, "the same text in the same app is one key")
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "%v", err)
	assert.NotContains(t, err.Error(), piiEmail, "the refusal never says the text")
	if de := domain.As(err); de != nil {
		for _, d := range de.Details {
			assert.NotContains(t, d.Message+d.Code+d.Field, piiEmail)
		}
	}

	// another text is another key; the same text in another app is another key
	f3 := newForest(s3ID)
	f3.session.ExternalID = piiOther
	require.NoError(t, p.Sealed.CreateSession(ctx, f3.session, []domain.Agent{f3.one, f3.two}, []domain.Message{boot(f3, f3.one), boot(f3, f3.two)}, nil))
	f4 := newForest(s4ID)
	f4.session.App = "other"
	f4.session.ExternalID = piiEmail
	require.NoError(t, p.Sealed.CreateSession(ctx, f4.session, []domain.Agent{f4.one, f4.two}, []domain.Message{boot(f4, f4.one), boot(f4, f4.two)}, nil))
	r1, err := p.Raw.GetSession(ctx, s1ID)
	require.NoError(t, err)
	r4, err := p.Raw.GetSession(ctx, f4.session.ID)
	require.NoError(t, err)
	assert.NotEqual(t, r1.ExternalID, r4.ExternalID, "a digest is a function of the app's scope")
	p.noText(t, "care", piiEmail, piiOther)
	p.noText(t, "other", piiEmail)
}

func testPIILabel(t *testing.T, p PIIStores) {
	ctx := context.Background()
	f := piiSession(t, p.Sealed, s1ID, func(s *domain.Session) {
		s.Labels = map[string]string{"owner": piiEmail, "tier": "gold"}
	})
	got, err := p.Sealed.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"owner": piiEmail, "tier": "gold"}, got.Labels)
	require.Contains(t, got.LabelDigests, "owner")
	assert.True(t, domain.IsPIIForm(got.LabelDigests["owner"]), "telemetry stamps the digest, never the text")
	assert.NotContains(t, got.LabelDigests, "tier")

	raw, err := p.Raw.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.True(t, domain.IsPIIForm(raw.Labels["owner"]))
	assert.Equal(t, "gold", raw.Labels["tier"], "a value that is not flagged stays clear")
	assert.True(t, domain.IsSealed(raw.LabelSealed["owner"]))
	assert.NotContains(t, raw.LabelSealed, "tier")
	p.noText(t, "care", piiEmail)

	for _, labels := range []map[string]string{{"owner": piiEmail}, {"tier": "gold"}, {"owner": piiEmail, "tier": "gold"}} {
		found, err := p.Sealed.FindSessions(ctx, domain.SessionFilter{App: "care", Labels: labels})
		require.NoError(t, err)
		require.Len(t, found, 1, "labels %v", labels)
		assert.Equal(t, piiEmail, found[0].Labels["owner"])
	}
	none, err := p.Sealed.FindSessions(ctx, domain.SessionFilter{App: "care", Labels: map[string]string{"owner": piiOther}})
	require.NoError(t, err)
	assert.Empty(t, none)
}

func testPIILabelCommit(t *testing.T, p PIIStores) {
	ctx := context.Background()
	f := piiSession(t, p.Sealed, s1ID, func(s *domain.Session) {})
	commit := func(_ int, labels map[string]string) {
		t.Helper()
		c, ok, err := p.Sealed.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, p.Sealed.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Labels: labels,
				Notes: []domain.Note{domain.LabelsNote(labels)}}}, T0()))
		require.NoError(t, p.Sealed.ReleaseLease(ctx, f.one.ID, c.Agent.Epoch))
	}
	commit(1, map[string]string{"contact": piiEmail, "stage": "open"})
	got, err := p.Sealed.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, piiEmail, got.Labels["contact"])
	assert.Equal(t, "open", got.Labels["stage"])
	assert.Equal(t, "abc", got.Labels["correlation_id"], "the labels written before are kept")
	raw, err := p.Raw.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.True(t, domain.IsPIIForm(raw.Labels["contact"]))
	assert.True(t, domain.IsSealed(raw.LabelSealed["contact"]))
	p.noText(t, "care", piiEmail)
	found, err := p.Sealed.FindSessions(ctx, domain.SessionFilter{App: "care", Labels: map[string]string{"contact": piiEmail}})
	require.NoError(t, err)
	assert.Len(t, found, 1)

	// the label written again, now clear: its sealed text goes, its digest form with it
	commit(1, map[string]string{"contact": "none"})
	got, err = p.Sealed.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, "none", got.Labels["contact"])
	assert.NotContains(t, got.LabelDigests, "contact")
	raw, err = p.Raw.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, "none", raw.Labels["contact"])
	assert.NotContains(t, raw.LabelSealed, "contact")
}

func testPIIInstanceKey(t *testing.T, p PIIStores) {
	ctx := context.Background()
	f := createForest(t, p.Sealed, s1ID)
	inst := instance(f, "assist", piiEmail)
	a, created, err := p.Sealed.EnsureRootInstance(ctx, inst, T0())
	require.NoError(t, err)
	require.True(t, created)
	assert.Equal(t, piiEmail, a.InstanceKey, "the opener is handed the key it gave")

	got, err := p.Sealed.GetAgent(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, piiEmail, got.InstanceKey, "a read through the codec gives the key back, so a grant is judged on it")
	assert.True(t, domain.IsPIIForm(strings.TrimSuffix(strings.TrimPrefix(got.Name, "assist["), "]")), "the name carries the digest form: %q", got.Name)
	assert.NotContains(t, got.Name, piiEmail)

	raw, err := p.Raw.GetAgent(ctx, a.ID)
	require.NoError(t, err)
	assert.True(t, domain.IsPIIForm(raw.InstanceKey))
	assert.True(t, domain.IsSealed(raw.InstanceKeySealed))
	assert.NotContains(t, raw.Name+raw.InstanceKey+raw.InstanceKeySealed, piiEmail)
	p.noText(t, "care", piiEmail)

	// the same key again is the same instance; another key is another
	again, created, err := p.Sealed.EnsureRootInstance(ctx, instance(f, "assist", piiEmail), T0())
	require.NoError(t, err)
	assert.False(t, created, "the digest in the unique key makes the open idempotent")
	assert.Equal(t, a.ID, again.ID)
	other := instance(f, "assist", piiOther)
	other.Agent.ID = id("inst2")
	other.Boot = boot(f, other.Agent)
	b, created, err := p.Sealed.EnsureRootInstance(ctx, other, T0())
	require.NoError(t, err)
	assert.True(t, created)
	assert.NotEqual(t, a.ID, b.ID)
	p.noText(t, "care", piiEmail, piiOther)

	// a clear key beside it stays clear
	clear := instance(f, "assist", "p1")
	clear.Agent.ID = id("inst3")
	clear.Boot = boot(f, clear.Agent)
	c, created, err := p.Sealed.EnsureRootInstance(ctx, clear, T0())
	require.NoError(t, err)
	require.True(t, created)
	rawC, err := p.Raw.GetAgent(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, "p1", rawC.InstanceKey)
	assert.Equal(t, "assist[p1]", rawC.Name)
	assert.Empty(t, rawC.InstanceKeySealed)
}

func testPIIFork(t *testing.T, p PIIStores) {
	ctx := context.Background()
	f := piiSession(t, p.Sealed, s1ID, func(s *domain.Session) {
		s.ExternalID = piiEmail
		s.Labels = map[string]string{"owner": piiEmail}
	})
	inst := instance(f, "assist", piiEmail)
	_, created, err := p.Sealed.EnsureRootInstance(ctx, inst, T0())
	require.NoError(t, err)
	require.True(t, created)
	fork, _ := forkAllAt(t, p.Sealed, s1ID, endPos(t, p.Sealed, s1ID))
	got, err := p.Sealed.GetSession(ctx, fork.ID)
	require.NoError(t, err)
	assert.Equal(t, piiEmail, got.Labels["owner"], "the fork reads the label the origin held")
	assert.Empty(t, got.ExternalID, "a fork has no external id of its own")
	ags, err := p.Sealed.ListAgents(ctx, fork.ID)
	require.NoError(t, err)
	var keys []string
	for _, a := range ags {
		if a.InstanceKey != "" {
			keys = append(keys, a.InstanceKey)
		}
	}
	assert.Equal(t, []string{piiEmail}, keys, "the copied instance reads its key")
	p.noText(t, "care", piiEmail)
}

func testPIIClear(t *testing.T, p PIIStores) {
	ctx := context.Background()
	f := piiSession(t, p.Sealed, s1ID, func(s *domain.Session) {
		s.ExternalID = "order-1042"
		s.Labels = map[string]string{"owner": "ops"}
	})
	raw, err := p.Raw.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, "order-1042", raw.ExternalID)
	assert.Empty(t, raw.ExternalSealed)
	assert.Empty(t, raw.LabelSealed)
	found, err := p.Sealed.FindSessions(ctx, domain.SessionFilter{App: "care", ExternalID: "order-1042", Labels: map[string]string{"owner": "ops"}})
	require.NoError(t, err)
	assert.Len(t, found, 1)
	got, err := p.Sealed.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Empty(t, got.LabelDigests)
}

func testPIIFormRefused(t *testing.T, p PIIStores) {
	f := newForest(s1ID)
	f.session.ExternalID = domain.PIIFormPrefix + "abc"
	err := p.Sealed.CreateSession(context.Background(), f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePIIForm), "%v", err)
}

// PIIPlant writes a session whose external id, labels and an instance key are
// the two texts the detector flags (email, other), commits a label, forks it,
// and returns, for a test that dumps the store's own storage (a database's
// tables, a file) and asserts neither text is in it.
func PIIPlant(t *testing.T, s domain.CoordinationStore, email, other string) {
	t.Helper()
	ctx := context.Background()
	f := piiSession(t, s, s1ID, func(ses *domain.Session) {
		ses.ExternalID = email
		ses.Labels = map[string]string{"owner": email, "second": other}
	})
	_, created, err := s.EnsureRootInstance(ctx, instance(f, "assist", other), T0())
	require.NoError(t, err)
	require.True(t, created)
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	labels := map[string]string{"contact": email}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Labels: labels, Notes: []domain.Note{domain.LabelsNote(labels)}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, f.one.ID, c.Agent.Epoch))
	forkAllAt(t, s, s1ID, endPos(t, s, s1ID))
}
