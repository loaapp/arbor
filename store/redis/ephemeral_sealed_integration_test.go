//go:build integration

package redis_test

import (
	"testing"

	goredis "github.com/redis/go-redis/v9"

	"github.com/loaapp/arbor/content/ephemeral"
	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ephemeraltest"
	"github.com/loaapp/arbor/store/integtest"
)

// The ephemeral store's contract through the content codec
// (docs/2026-12-26-design-content-encryption.md §9, wave C8), on miniredis
// and on a real Valkey: the same suites the plain store passes, with the
// stream payload and text, ctx.kv values and the context cache sealed on the
// way in and opened on the way out.

func sealed(inner domain.EphemeralStore) domain.EphemeralStore {
	return ephemeral.Seal(inner, sealtest.New().Sealer)
}

func TestEphemeralStore_ContractSealed(t *testing.T) {
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		s, _ := integtest.NewEphemeralStore(t, ephemeraltest.T0())
		return sealed(s)
	})
}

func TestEphemeralStore_FaultsSealed(t *testing.T) {
	ephemeraltest.RunFaults(t, func(t *testing.T) (domain.EphemeralStore, func(bool)) {
		s, mr := integtest.NewEphemeralStore(t, ephemeraltest.T0())
		return sealed(s), func(down bool) {
			if down {
				mr.SetError("LOADING Redis is loading the dataset in memory (injected)")
			} else {
				mr.SetError("")
			}
		}
	})
}

func TestEphemeralStore_RefusalsSealed(t *testing.T) {
	ephemeraltest.RunRefusals(t, func(t *testing.T) (domain.EphemeralStore, func(bool), func(bool)) {
		s, mr := integtest.NewEphemeralStore(t, ephemeraltest.T0())
		set := func(msg string) func(bool) {
			return func(on bool) {
				if on {
					mr.SetError(msg)
				} else {
					mr.SetError("")
				}
			}
		}
		return sealed(s), set("NOPERM User default has no permissions to run the command (injected)"), set("LOADING Redis is loading the dataset in memory (injected)")
	})
}

func TestValkey_EphemeralContractSealed(t *testing.T) {
	srv := integtest.StartValkey(t)
	commands := srv.Client(commandsPoolOf(2))
	readers := srv.Client(readersPoolOf(16))
	admin := srv.Client()
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		return sealed(integtest.NewValkeyStoreWithReaders(t, commands, readers, admin))
	})
}

func TestValkeyCluster_EphemeralContractSealed(t *testing.T) {
	cl := integtest.StartValkeyCluster(t)
	commands := cl.Client(func(o *goredis.ClusterOptions) { o.PoolSize = 2; o.MaxRetries = -1 })
	readers := cl.Client(func(o *goredis.ClusterOptions) { o.PoolSize = 16; o.MaxRetries = -1 })
	admin := cl.Client()
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		return sealed(integtest.NewValkeyStoreWithReaders(t, commands, readers, admin))
	})
}
