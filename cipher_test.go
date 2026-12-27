package arbor_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	contentcipher "github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/usecase"
)

// fixedCipher is a deployment's own library behind domain.Cipher.
type fixedCipher struct{ domain.IdentityCipher }

// A node with no cipher wired is an unencrypted node (the identity
// cipher); WithCipher brings a deployment's own (docs/configuration-model.md §7).
func TestWithCipherReplacesTheIdentityCipher(t *testing.T) {
	ctx := context.Background()
	plain, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "plain"})
	require.NoError(t, err)
	assert.Equal(t, domain.IdentityCipher{}, plain.Cipher)

	own := fixedCipher{}
	wired, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "wired"}, arbor.WithCipher(own))
	require.NoError(t, err)
	assert.Equal(t, own, wired.Cipher)
}

// syncBuffer is a log writer the node and the test share.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// A node with a root key (--master-key-ref, resolved by the node's
// environment or what WithSecretResolver wired) runs the envelope cipher:
// its records are sealed under their scope's key; one without warns at
// boot that secrets are stored in clear.
func TestARootKeyTurnsTheEnvelopeCipherOn(t *testing.T) {
	ctx := context.Background()
	root := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	resolver := arbor.WithSecretResolver(staticSecrets{"ARBOR_ROOT": root, "env/root": root, "SHORT": "c2hvcnQ="})

	a, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "enc", MasterKeyRef: "secret:ARBOR_ROOT"}, resolver)
	require.NoError(t, err)
	_, ok := a.Cipher.(*secrets.EnvelopeCipher)
	require.True(t, ok, "the envelope cipher: %T", a.Cipher)
	_, err = a.SecretPlane.Put(ctx, domain.PartitionScope("support", "acme"), "hook", "tok-SECRET-9", "ops")
	require.NoError(t, err)
	raw, err := a.Stores.Secrets.Get(ctx, domain.PartitionScope("support", "acme"), secrets.KindSecret, "hook")
	require.NoError(t, err)
	assert.Equal(t, "app/support/partition/acme#v1", raw.Envelope.KeyID)
	v, err := a.Secrets.ResolveIn(ctx, domain.SecretContext{App: "support", Partition: "acme"}, "hook")
	require.NoError(t, err)
	assert.Equal(t, "tok-SECRET-9", v)

	// erase by partition destroys the partition's key
	res, err := a.ErasePartition.Do(domain.WithIdentity(ctx, arbortest.Service), usecase.ErasePartitionCmd{App: "support", Partition: "acme"})
	require.NoError(t, err)
	assert.Equal(t, &domain.ScopeErased{Scope: domain.PartitionScope("support", "acme"), Secrets: 1, KeyDestroyed: true}, res.Secrets)
	_, err = a.Cipher.Decrypt(ctx, domain.PartitionScope("support", "acme"), raw.ID(), raw.Envelope)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "a backup's copy never opens again: %v", err)

	// the convention, secret:env/root, when the resolver answers it
	conv, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "conv"}, resolver)
	require.NoError(t, err)
	_, ok = conv.Cipher.(*secrets.EnvelopeCipher)
	assert.True(t, ok, "secret:env/root by convention: %T", conv.Cipher)

	for name, ref := range map[string]string{"absent": "secret:NOT_SET_ANYWHERE", "short": "secret:SHORT"} {
		_, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: name, MasterKeyRef: ref}, resolver)
		require.Error(t, err, "%s: a root asked for and not had is a boot error", name)
		assert.NotContains(t, err.Error(), "c2hvcnQ=", "the error never carries the value")
	}

	var logs syncBuffer
	plain, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "plain", LogWriter: &logs})
	require.NoError(t, err)
	assert.Equal(t, domain.IdentityCipher{}, plain.Cipher)
	assert.Contains(t, logs.String(), "secrets are stored in clear")
}

// WithContentKeySource and WithContentCipher (docs/2026-12-26-design-content-encryption.md)
// keep the choice and seal the kernel's content through it (C3), and leave
// the secret plane's cipher alone: that one is WithCipher's.
func TestTheContentOptionsKeepTheChoiceAndLeaveTheSecretPlaneAlone(t *testing.T) {
	ctx := context.Background()
	plain, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "plain"})
	require.NoError(t, err)
	assert.Nil(t, plain.ContentKeySource)
	assert.Nil(t, plain.ContentCipher)

	clock := ciphertest.NewClock(time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC))
	src := ciphertest.NewFake(clock)
	own := contentcipher.New(src, clock)
	wired, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "wired"},
		arbor.WithContentKeySource(src), arbor.WithContentCipher(own))
	require.NoError(t, err)
	assert.Same(t, src, wired.ContentKeySource)
	assert.Same(t, own, wired.ContentCipher)
	assert.Equal(t, domain.IdentityCipher{}, wired.Cipher, "the secret plane's cipher is WithCipher's alone")
	assert.Zero(t, src.Calls(), "nothing asked the key source for a key")
}

// The environment keeps its content mode (docs/2026-12-26-design-content-
// encryption.md, "The first boot"): the first node to open a database records
// plain or sealed, and a node of the other mode refuses the database,
// conflict.content_mode, rather than read clear rows as sealed or the reverse.
func TestADatabaseKeepsTheContentModeItWasMadeIn(t *testing.T) {
	ctx := context.Background()
	clock := ciphertest.NewClock(time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC))
	sealing := func() arbor.Option { return arbor.WithContentKeySource(ciphertest.NewFake(clock)) }
	for name, c := range map[string]struct{ first, second []arbor.Option }{
		"plain then sealed": {nil, []arbor.Option{sealing()}},
		"sealed then plain": {[]arbor.Option{sealing()}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := arbor.Config{Store: "sqlite", Ephemeral: "memory", DataDir: t.TempDir(), Secret: "test", NodeID: "mode", Behavior: "echo"}
			first, err := arbor.New(ctx, cfg, c.first...)
			require.NoError(t, err)
			require.NoError(t, first.Stores.Close(ctx))
			again, err := arbor.New(ctx, cfg, c.first...)
			require.NoError(t, err, "the mode it was made in opens it")
			require.NoError(t, again.Stores.Close(ctx))
			_, err = arbor.New(ctx, cfg, c.second...)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, domain.CodeContentMode), "the other mode is refused: %v", err)
		})
	}
}
