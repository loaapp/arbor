package kernel_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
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
	coordtest.RunSkipping(t, func(t *testing.T) domain.CoordinationStore {
		return coordtest.Stating(kernel.UnsafeAllowFork(kernel.Seal(memory.NewCoordinationStore(), realCipher())))
	}, sealedSkips())
}

// The sealing codec over SQLite passes the same suite as over memory.
func TestSealedSQLiteStoreKeepsTheContract(t *testing.T) {
	skip := sealedSkips()
	skip["Bindings/StreamPrevIsTheDefinitionsOnGeneratedSessions"] = "run by the store's integration run (store/sqlite/streamprev_full_test.go)"
	coordtest.RunSkipping(t, func(t *testing.T) domain.CoordinationStore {
		st, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		return coordtest.Stating(kernel.UnsafeAllowFork(kernel.Seal(st, realCipher())))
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

// c4 is why the scenarios below do not run on the sealing codec yet: a fork
// or an import renames the ids it copies (the actors', the calls', the
// messages') with a rewrite the stores make inside the values they hold, and
// a sealed value is opaque to it. Wave C4 moves that rewrite into the codec,
// which holds the plaintext; until it lands, a fork or an import of a
// session on a sealing node keeps the origin's ids inside its sealed content.
// The plain codec runs every one of them (TestWrappedMemoryStoreKeepsTheContract).
const c4 = "C4: the fork and import id rewrite does not reach inside sealed values yet"

func sealedSkips() map[string]string {
	return map[string]string{
		"Ledger/ActorLedgerFork":                                        c4,
		"Sessions/ForkKeepsParked":                                      c4,
		"Sessions/ForkOfAForkReadsItsOwnStates":                         c4,
		"Sessions/ForkOfAForkRekeysOnce":                                c4,
		"Sessions/ForkOfAnImportReadsItsOwnStates":                      c4,
		"Sessions/ForkOfAReplayForkKeepsTheReplayNotes":                 c4,
		"Sessions/ForkParkAndUnparkByPosition":                          c4,
		"Sessions/ForkRekeysNotesAtTheirEdges":                          c4,
		"Sessions/ForkRekeysTheLoopNotesCallIds":                        c4,
		"Sessions/ForkSession":                                          c4,
		"Sessions/ForkWithOverlappingIDsRekeysAsRekeyIDs":               c4,
		"Sessions/ImportAPrefix":                                        c4,
		"Sessions/ImportDerivesTheIndex":                                c4,
		"Sessions/ImportDerivesTheIndexPastABounce":                     c4,
		"Sessions/ImportRekeysTheLoopNotesAndTheBoundNote":              c4,
		"Sessions/ImportRoundTrip":                                      c4,
		"Sessions/ImportTwiceIsTwoSessions":                             c4,
		"Sessions/PrefixOfAForksArchiveIsCut":                           c4,
		"Steps/ATerminateToAClosingOrClosedChildEndsItsLiveDescendants": c4,
	}
}

// The skip list is only what the guard makes impossible: a scenario that
// forks or imports. A name that is neither is a scenario hidden by mistake,
// and the suite already fails on a name it does not have.
func TestTheSealedSkipsNameOnlyForkAndImportScenarios(t *testing.T) {
	// two scenarios use a fork or an import without saying so in their name
	others := map[string]string{
		"Steps/ATerminateToAClosingOrClosedChildEndsItsLiveDescendants": "imports its forest first",
		"Ledger/ActorLedgerFork": "reads a fork",
	}
	for name := range sealedSkips() {
		if _, ok := others[name]; ok {
			continue
		}
		assert.Regexp(t, `/(Fork|Import|PrefixOfAFork)`, name, "a skip that is neither a fork nor an import")
	}
}
