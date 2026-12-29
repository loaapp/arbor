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
	"github.com/loaapp/arbor/domain/piitest"
	"github.com/loaapp/arbor/store/postgres"
)

// TestSealedPostgresStoreKeepsTheContract is the contract suite through the
// sealing codec (content/kernel) over the Postgres store, with the built-in
// cipher over the fake key source: every content field is sealed on the way
// in and opened on the way out, the content_scope trigger states each row's
// scope, the keyed digests name the blobs, and what the suite reads back is
// what it wrote, the forks and imports included (the codec renames the ids
// inside what it seals, content/kernel/fork.go).
func TestSealedPostgresStoreKeepsTheContract(t *testing.T) {
	coordtest.Run(t, func(t *testing.T) domain.CoordinationStore {
		pool := newPool(t)
		s, err := postgres.NewCoordinationStore(context.Background(), pool)
		require.NoError(t, err)
		clock := ciphertest.NewClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
		return coordtest.Stating(kernel.Seal(s, cipher.New(ciphertest.NewFake(clock), clock)))
	})
}

// The garbage rule with a fork's own rewritten blobs and the shared ones, through
// the codec over Postgres (coordtest.LedgerBlobsSealed).
func TestSealedLedgerBlobsOnPostgres(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	clock := ciphertest.NewClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	coordtest.LedgerBlobsSealed(t, coordtest.Stating(kernel.Seal(s, cipher.New(ciphertest.NewFake(clock), clock))), func() int {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM ledger_blob`).Scan(&n))
		return n
	})
}

// A flagged control field through the sealing codec over Postgres
// (coordtest.RunPII): the digest form is the unique key and the lookup's
// column, the sealed text sits beside it, and no row holds the text.
func TestAFlaggedControlFieldIsSealedAndFoundByDigestOnPostgres(t *testing.T) {
	coordtest.RunPII(t, func(t *testing.T) coordtest.PIIStores {
		pool := newPool(t)
		s, err := postgres.NewCoordinationStore(context.Background(), pool)
		require.NoError(t, err)
		clock := ciphertest.NewClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
		sealed := kernel.Seal(s, cipher.New(ciphertest.NewFake(clock), clock)).WithPIIDetector(piitest.NewMemory())
		return coordtest.PIIStores{Sealed: coordtest.Stating(sealed), Raw: s}
	})
}

// What a raw dump of the database holds: not the text, in any column of any table.
func TestAFlaggedControlFieldIsInNoColumnOfThePostgresDatabase(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	clock := ciphertest.NewClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	sealed := coordtest.Stating(kernel.Seal(s, cipher.New(ciphertest.NewFake(clock), clock)).WithPIIDetector(piitest.NewMemory()))
	coordtest.PIIPlant(t, sealed, "ann@example.com", "bob@example.org")
	for _, table := range []string{"session", "agent", "ledger_event", "turn_step", "message"} {
		var dump string
		require.NoError(t, pool.QueryRow(ctx, `SELECT coalesce(string_agg(t::text, E'\n'), '') FROM `+table+` t`).Scan(&dump))
		require.NotContains(t, dump, "ann@example.com", "table %s", table)
		require.NotContains(t, dump, "bob@example.org", "table %s", table)
		require.NotContains(t, dump, "ann%40example.com", "table %s", table)
	}
}
