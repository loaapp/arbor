package storetest

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/secrets"
)

// RunContent holds the envelope cipher over a secret store to the content
// seam's contract (domain/ciphertest): as a key source, and under the
// built-in content cipher over it.
func RunContent(t *testing.T, open func(t *testing.T) secrets.Store) {
	t.Helper()
	ciphertest.Run(t, func(t *testing.T) ciphertest.Harness {
		clock := ciphertest.NewClock(time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC))
		root := make([]byte, secrets.RootKeyBytes)
		for i := range root {
			root[i] = byte(i + 1)
		}
		env, err := secrets.NewEnvelopeCipher(open(t), root, clock)
		if err != nil {
			t.Fatal(err)
		}
		src := &faultySource{KeySource: env.KeySource()}
		return ciphertest.Harness{
			Cipher:  cipher.New(src, clock),
			Source:  src,
			Advance: clock.Advance,
			Calls:   func() int { return int(src.calls.Load()) },
			SetDown: func(down bool) { src.mu.Lock(); src.down = down; src.mu.Unlock() },
		}
	})
}

// faultySource counts the calls of a key source and takes it down on
// demand, as a key service is.
type faultySource struct {
	domain.KeySource
	calls atomic.Int64
	mu    sync.Mutex
	down  bool
}

func (f *faultySource) enter() error {
	f.calls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return domain.New(domain.CodeCipherUnavailable, "the key service is down").WithRetryable(true)
	}
	return nil
}

func (f *faultySource) DataKey(ctx context.Context, s domain.ScopeKey, v int) (domain.DataKey, error) {
	if err := f.enter(); err != nil {
		return domain.DataKey{}, err
	}
	return f.KeySource.DataKey(ctx, s, v)
}

func (f *faultySource) Subkey(ctx context.Context, s domain.ScopeKey, v int, p string) ([]byte, error) {
	if err := f.enter(); err != nil {
		return nil, err
	}
	return f.KeySource.Subkey(ctx, s, v, p)
}

func (f *faultySource) Rotate(ctx context.Context, s domain.ScopeKey) (int, error) {
	if err := f.enter(); err != nil {
		return 0, err
	}
	return f.KeySource.Rotate(ctx, s)
}

func (f *faultySource) Destroy(ctx context.Context, s domain.ScopeKey) error {
	if err := f.enter(); err != nil {
		return err
	}
	return f.KeySource.Destroy(ctx, s)
}

func (f *faultySource) DigestKey(ctx context.Context, s domain.ScopeKey, g int) (domain.DigestKey, error) {
	if err := f.enter(); err != nil {
		return domain.DigestKey{}, err
	}
	return f.KeySource.DigestKey(ctx, s, g)
}

func (f *faultySource) ReplaceDigestKey(ctx context.Context, s domain.ScopeKey) (int, error) {
	if err := f.enter(); err != nil {
		return 0, err
	}
	return f.KeySource.ReplaceDigestKey(ctx, s)
}
