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
