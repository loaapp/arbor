package arbor_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/usecase"
)

// A partition's erase destroys its key, and the quality module's prefix home and
// the coding module's output home carry the partition (owner D16,
// docs/2026-12-26-design-content-encryption.md), so what they hold is sealed
// under it: the blobs are unreadable after the erase by the key's destruction,
// whatever the modules' own rows say. The blobs here have no case and no
// workspace behind them, so no module deletes them: only the key's loss does.
func TestAPartitionEraseLeavesItsPrefixAndOutputBlobsUnreadable(t *testing.T) {
	clock := ciphertest.NewClock(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	keys := ciphertest.NewFake(clock)
	// one key source for the content and the secret plane, as an embedder with a KMS wires it
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithContentKeySource(keys), arbor.WithCipher(secrets.CipherOver(keys, clock))))
	svc := n.Identity("svc", domain.AudienceService)
	const app = "support"
	homes := map[string]string{
		"quality, ashfall":      quality.Home(app, "ashfall"),
		"coding, ashfall":       coding.Home(app, "ashfall"),
		"quality, emberfall":    quality.Home(app, "emberfall"),
		"coding, emberfall":     coding.Home(app, "emberfall"),
		"quality, no partition": quality.Home(app, ""),
	}
	refs := map[string]string{}
	for name, home := range homes {
		a, err := n.App.Stores.Artifacts.Put(n.Ctx, home, "text/plain", []byte("PLANT-"+name+" the customer's account"), "ops", arbortest.Start)
		require.NoError(t, err, name)
		refs[name] = a.Ref
		_, data, err := n.App.Stores.Artifacts.Get(n.Ctx, home, a.Ref)
		require.NoError(t, err, name)
		assert.Contains(t, string(data), "PLANT-", name)
	}

	_, err := n.App.ErasePartition.Do(svc.Context(n.Ctx), usecase.ErasePartitionCmd{App: app, Partition: "ashfall"})
	require.NoError(t, err)

	for _, name := range []string{"quality, ashfall", "coding, ashfall"} {
		_, _, err := n.App.Stores.Artifacts.Get(n.Ctx, homes[name], refs[name])
		assert.True(t, domain.HasCode(err, "not_found.cipher_key"), "%s: the partition's key is gone: %v", name, err)
	}
	for _, name := range []string{"quality, emberfall", "coding, emberfall", "quality, no partition"} {
		_, data, err := n.App.Stores.Artifacts.Get(n.Ctx, homes[name], refs[name])
		require.NoError(t, err, "%s: another partition's, and the app's own, are readable", name)
		assert.Contains(t, string(data), "PLANT-")
	}
}
