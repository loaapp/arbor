package kernel_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/kernel"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
)

// The pass-through codec seals nothing, so the whole contract suite passes
// through it as through the store beneath (a behaviour difference between
// the plain and the wrapped store is a bug in the codec).

func TestWrappedMemoryStoreKeepsTheContract(t *testing.T) {
	coordtest.Run(t, func(t *testing.T) domain.CoordinationStore {
		return kernel.Wrap(memory.NewCoordinationStore())
	})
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
