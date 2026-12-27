//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/content/kernel"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/postgres"
)

// TestSealedPostgresStoreKeepsTheContract is the contract suite through the
// sealing codec (content/kernel) over the Postgres store, with the built-in
// cipher over the fake key source: every content field is sealed on the way
// in and opened on the way out, the content_scope trigger states each row's
// scope, the keyed digests name the blobs, and what the suite reads back is
// what it wrote. The scenarios of c4 (a fork or an import renames ids inside
// sealed values, which is wave C4's) are the same list the memory and SQLite
// runs name (content/kernel/kernel_test.go).
func TestSealedPostgresStoreKeepsTheContract(t *testing.T) {
	coordtest.RunSkipping(t, func(t *testing.T) domain.CoordinationStore {
		pool := newPool(t)
		s, err := postgres.NewCoordinationStore(context.Background(), pool)
		require.NoError(t, err)
		clock := ciphertest.NewClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
		return coordtest.Stating(kernel.UnsafeAllowFork(kernel.Seal(s, cipher.New(ciphertest.NewFake(clock), clock))))
	}, sealedSkips())
}

const c4Reason = "C4: the fork and import id rewrite does not reach inside sealed values yet"

func sealedSkips() map[string]string {
	return map[string]string{
		"Ledger/ActorLedgerFork":                                        c4Reason,
		"Sessions/ForkKeepsParked":                                      c4Reason,
		"Sessions/ForkOfAForkReadsItsOwnStates":                         c4Reason,
		"Sessions/ForkOfAForkRekeysOnce":                                c4Reason,
		"Sessions/ForkOfAnImportReadsItsOwnStates":                      c4Reason,
		"Sessions/ForkOfAReplayForkKeepsTheReplayNotes":                 c4Reason,
		"Sessions/ForkParkAndUnparkByPosition":                          c4Reason,
		"Sessions/ForkRekeysNotesAtTheirEdges":                          c4Reason,
		"Sessions/ForkRekeysTheLoopNotesCallIds":                        c4Reason,
		"Sessions/ForkSession":                                          c4Reason,
		"Sessions/ForkWithOverlappingIDsRekeysAsRekeyIDs":               c4Reason,
		"Sessions/ImportAPrefix":                                        c4Reason,
		"Sessions/ImportDerivesTheIndex":                                c4Reason,
		"Sessions/ImportDerivesTheIndexPastABounce":                     c4Reason,
		"Sessions/ImportRekeysTheLoopNotesAndTheBoundNote":              c4Reason,
		"Sessions/ImportRoundTrip":                                      c4Reason,
		"Sessions/ImportTwiceIsTwoSessions":                             c4Reason,
		"Sessions/PrefixOfAForksArchiveIsCut":                           c4Reason,
		"Steps/ATerminateToAClosingOrClosedChildEndsItsLiveDescendants": c4Reason,
	}
}
