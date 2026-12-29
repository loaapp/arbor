package arbor_test

import (
	"context"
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
	"github.com/loaapp/arbor/usecase"
)

func bootContent(t *testing.T, c arbor.Config, opts ...arbor.Option) (*arbor.App, error) {
	t.Helper()
	c.Store, c.Ephemeral, c.DataDir = "sqlite", "memory", t.TempDir() // a node with something at rest
	c.Behavior, c.Secret, c.NodeID = "echo", "test", "content"
	a, err := arbor.New(context.Background(), c, opts...)
	if err == nil {
		t.Cleanup(func() { _ = a.Stores.Close(context.Background()) })
	}
	return a, err
}

// --content-encryption: auto seals when a key is there and stores in clear
// with a warning when none is; on refuses without a key; off is refused on a
// node that is not --dev unless --allow-clear-content says so, and never
// beside a key source an embedder gave.
func TestContentEncryptionModes(t *testing.T) {
	clock := ciphertest.NewClock(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	keyed := arbor.WithCipher(secrets.CipherOver(ciphertest.NewFake(clock), clock))

	a, err := bootContent(t, arbor.Config{})
	require.NoError(t, err)
	assert.Nil(t, a.Content, "auto with no key stores in clear")
	a, err = bootContent(t, arbor.Config{}, keyed)
	require.NoError(t, err)
	assert.NotNil(t, a.Content, "auto with a key seals")

	_, err = bootContent(t, arbor.Config{ContentEncryption: "on"})
	assert.True(t, domain.HasCode(err, domain.CodeCipherUnavailable), "%v", err)
	a, err = bootContent(t, arbor.Config{ContentEncryption: "on"}, keyed)
	require.NoError(t, err)
	assert.NotNil(t, a.Content)

	_, err = bootContent(t, arbor.Config{ContentEncryption: "off"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "off needs --allow-clear-content: %v", err)
	a, err = bootContent(t, arbor.Config{ContentEncryption: "off", AllowClearContent: true}, keyed)
	require.NoError(t, err)
	assert.Nil(t, a.Content, "off stores in clear even with a key")
	_, err = bootContent(t, arbor.Config{ContentEncryption: "off", Dev: true})
	assert.NoError(t, err, "a dev node may")
	_, err = bootContent(t, arbor.Config{ContentEncryption: "off", AllowClearContent: true}, arbor.WithContentKeySource(ciphertest.NewFake(clock)))
	assert.True(t, domain.HasCode(err, "req.invalid"), "off beside a key source: %v", err)
	_, err = bootContent(t, arbor.Config{ContentEncryption: "maybe"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = bootContent(t, arbor.Config{ContentSegmentKiB: 1 << 20})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// A node of the other content mode refuses a database (the first boot
// records it), and the warning of a node in clear is on its reflection.
func TestAClearNodeWarnsAndASealedOneDoesNot(t *testing.T) {
	clock := ciphertest.NewClock(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	plain, err := bootContent(t, arbor.Config{})
	require.NoError(t, err)
	sealedNode, err := bootContent(t, arbor.Config{}, arbor.WithCipher(secrets.CipherOver(ciphertest.NewFake(clock), clock)))
	require.NoError(t, err)
	has := func(a *arbor.App) bool {
		for _, w := range a.Warnings {
			if w.Code == domain.WarningContentInClear {
				return true
			}
		}
		return false
	}
	assert.True(t, has(plain), "a node that stores content in clear says so")
	assert.False(t, has(sealedNode))
}

// The consistency checker verifies by opening: a closed session whose
// scope's key is destroyed is reported unreadable, never as missing, never
// as clean, and the check does not fail.
func TestTheCheckerReportsADestroyedScopesSessionAsUnreadable(t *testing.T) {
	clock := ciphertest.NewClock(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	n := arbortest.New(t,
		arbortest.WithArborOptions(arbor.WithCipher(secrets.CipherOver(ciphertest.NewFake(clock), clock))),
		arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("PLANTED reply") }))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(arbortest.KeeperApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	mk := func(campaign string) string {
		sid := n.OpenAs(ops, app, map[string]any{"campaign": campaign}).Session.ID
		root := n.Say(sid, "table", "hello", ops)
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 1 })
		arbortest.CloseAndWait(t, n, sid, arbortest.Caller{Identity: arbortest.Service})
		return sid
	}
	gone, kept := mk("ashfall"), mk("emberfall")
	svc := arbortest.Caller{Identity: arbortest.Service}
	run := func() usecase.CheckAnswer {
		a, err := n.App.CheckConsistency.Do(svc.Context(n.Ctx), usecase.CheckCmd{App: app})
		require.NoError(t, err)
		return a
	}
	for _, f := range run().Findings {
		t.Fatalf("a sealed node's check is clean before the key goes: %+v", f)
	}
	// the partition's key is destroyed (a partial erase, a lost key) with its sessions left
	require.NoError(t, n.App.Content.Destroy(n.Ctx, domain.PartitionScope(app, "ashfall")))
	ans := run()
	var unreadable []string
	for _, f := range ans.Findings {
		assert.Equal(t, domain.CheckContent, f.Check, "%+v", f)
		assert.Equal(t, "content.unreadable", f.What)
		assert.NotContains(t, f.Detail, "PLANTED")
		unreadable = append(unreadable, f.Session)
	}
	assert.Equal(t, []string{gone}, unreadable, "the destroyed scope's session alone, and %s reads", kept)
	for _, s := range ans.Skipped {
		assert.NotEqual(t, gone, s.Session, "it is reported, not skipped")
	}
}
