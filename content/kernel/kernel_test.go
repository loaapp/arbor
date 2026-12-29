package kernel_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/content/kernel"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
)

// realCipher is the built-in content cipher over a Fake key source: what a
// node seals with, and a stand-in for a KMS beneath it.
func realCipher() *cipher.Cipher {
	clock := ciphertest.NewClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	return cipher.New(ciphertest.NewFake(clock), clock)
}

// The identity codec seals nothing, so the whole contract suite passes
// through it as through the store beneath (a behaviour difference between
// the plain and the wrapped store is a bug in the codec).

func TestWrappedMemoryStoreKeepsTheContract(t *testing.T) {
	coordtest.Run(t, func(t *testing.T) domain.CoordinationStore {
		return kernel.Wrap(memory.NewCoordinationStore())
	})
}

// The sealing codec over a real cipher passes the same suite: every
// content field is sealed on the way in and opened on the way out, and what
// the suite reads back is what it wrote. Stating gives each write the scope
// the production callers state.

func TestSealedMemoryStoreKeepsTheContract(t *testing.T) {
	coordtest.Run(t, func(t *testing.T) domain.CoordinationStore {
		return coordtest.Stating(kernel.Seal(memory.NewCoordinationStore(), realCipher()))
	})
}

// The sealing codec over SQLite passes the same suite as over memory.
func TestSealedSQLiteStoreKeepsTheContract(t *testing.T) {
	skip := map[string]string{"Bindings/StreamPrevIsTheDefinitionsOnGeneratedSessions": "run by the store's integration run (store/sqlite/streamprev_full_test.go)"}
	coordtest.RunSkipping(t, func(t *testing.T) domain.CoordinationStore {
		st, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		return coordtest.Stating(kernel.Seal(st, realCipher()))
	}, skip)
}

func TestWrappedSQLiteStoreKeepsTheContract(t *testing.T) {
	// the generated case of a stream's prev costs seconds on SQLite under the
	// race detector and runs in the store's own integration run, as in its
	// own contract test
	skip := map[string]string{"Bindings/StreamPrevIsTheDefinitionsOnGeneratedSessions": "run by the store's integration run (store/sqlite/streamprev_full_test.go)"}
	coordtest.RunSkipping(t, func(t *testing.T) domain.CoordinationStore {
		st, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		return kernel.Wrap(st)
	}, skip)
}

// The garbage rule with a fork's own rewritten blobs and the shared ones,
// through the codec on memory and on SQLite (coordtest.LedgerBlobsSealed).
func TestSealedLedgerBlobsOnMemory(t *testing.T) {
	inner := memory.NewCoordinationStore()
	coordtest.LedgerBlobsSealed(t, coordtest.Stating(kernel.Seal(inner, realCipher())), inner.BlobCount)
}

func TestSealedLedgerBlobsOnSQLite(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	defer st.Close()
	coordtest.LedgerBlobsSealed(t, coordtest.Stating(kernel.Seal(st, realCipher())), func() int {
		var n int
		require.NoError(t, st.DB().QueryRow(`SELECT count(*) FROM ledger_blob`).Scan(&n))
		return n
	})
}
