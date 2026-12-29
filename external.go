package arbor

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
	arborredis "github.com/loaapp/arbor/store/redis"
)

// openPostgres backs coordination with Postgres, its statements traced by
// tr (StoreTracer; nil none).
func openPostgres(ctx context.Context, url string, tr trace.Tracer) (domain.CoordinationStore, func() error, error) {
	cfg, err := postgres.ParsePoolConfig(url)
	if err != nil {
		return nil, nil, domain.Unavailable("postgres connect", err)
	}
	if t := StoreTracer(tr); t != nil {
		cfg.ConnConfig.Tracer = t
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, nil, domain.Unavailable("postgres connect", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, nil, domain.Unavailable("postgres ping", err)
	}
	coord, err := postgres.NewCoordinationStore(ctx, pool)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	return coord, func() error { pool.Close(); return nil }, nil
}

// The node's Redis client, every option stated (docs/model.md, the ephemeral
// store on Redis). go-redis's own defaults retry a command three times and a
// dial five times; the node's store sends writes whose reply may be lost (an
// automatic-id XADD above all), so the client never sends a command again by
// itself, and a server that is down is refused after one dial.
const (
	// redisMaxRetries is go-redis's -1: no command is sent again by the
	// client. A command whose connection broke after the server was handed
	// it may have been applied, and an automatic-id append sent again would
	// be a second entry. A transient network error reaches the caller as
	// unavailable (retryable) and the caller's own rules decide.
	redisMaxRetries = -1

	// redisDialerRetries is one dial attempt a connection: a server that is
	// down is refused at once, not after five attempts spaced 100 ms apart.
	redisDialerRetries = 1

	// redisDialTimeout bounds one dial: a host that does not answer is
	// refused after two seconds (a refused port answers at once).
	redisDialTimeout = 2 * time.Second

	// redisReadTimeout bounds the wait for a reply to one command (a
	// blocking XREAD has its own: its block plus ten seconds, the client's
	// rule). Five seconds is far past a command's time on a healthy server
	// and short enough that a held connection frees its caller.
	redisReadTimeout = 5 * time.Second

	// redisWriteTimeout bounds handing one command to the socket.
	redisWriteTimeout = 5 * time.Second

	// redisPingTimeout bounds the boot's check that the server answers.
	redisPingTimeout = 5 * time.Second

	// redisCommandsPoolPerCPU sizes the commands' pool, the connections of
	// every command but a blocking read (a turn's delta append, the pump's
	// deliver, the breaker's get, a hash write): ten a CPU, go-redis's own
	// default, kept as it was. It bounds the commands in flight at once to
	// the server; they are short, and a node's concurrency in them grows
	// with its cores (turns run in parallel), so the pool follows the cores.
	// On a cluster client the pool is one a server node.
	redisCommandsPoolPerCPU = 10

	// DefaultRedisReaders is the readers' pool: the connections of the
	// blocking reads, one a tail open on the node (an SSE stream of a
	// session, or its outbox's), held for each slice of the read
	// (store/redis blockSlice) until one reader a node fans out to its tails
	// is built (not yet). A fixed number, not a multiple of the cores: tails
	// are the node's clients, not its CPUs'. 256 is above the tails of the
	// load test's heaviest node (a hundred and twenty a node at 200 sessions
	// and two nodes), and read against the server's own limit on clients
	// (maxclients, 10,000 by default on Valkey and Redis; every node's two
	// pools count against it, the readers' 256 and the commands' ten a CPU):
	// a fleet of 25 nodes of 8 cores holds about 8,400 of them. When tails
	// outnumber the pool they wait for each other, as they waited before,
	// and a command never waits for one. --redis-readers sets it.
	DefaultRedisReaders = 256
)

// redisPools is the size of each of the store's two pools; zero is the
// default (redisCommandsPoolPerCPU a CPU, DefaultRedisReaders).
type redisPools struct{ Commands, Readers int }

func (p redisPools) withDefaults() redisPools {
	if p.Commands <= 0 {
		p.Commands = redisCommandsPoolPerCPU * runtime.GOMAXPROCS(0)
	}
	if p.Readers <= 0 {
		p.Readers = DefaultRedisReaders
	}
	return p
}

// noRetryHook marks every command the cluster client runs as one it must not
// send again after a network error. ClusterClient.process has a retry loop of
// its own beside MaxRetries (a network error is tried again on the same node,
// then on another, up to MaxRedirects times), and no option turns it off
// without also turning off the MOVED and ASK redirects a moved slot needs; the
// client's per-command NoRetry answer is consulted only on that branch, after
// the redirects. A command wrapped to answer NoRetry true still follows MOVED
// and ASK and is never sent again by a network error.
type noRetryHook struct{}

func (noRetryHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }

func (noRetryHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error { return next(ctx, noRetryCmd{cmd}) }
}

func (noRetryHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		out := make([]goredis.Cmder, len(cmds))
		for i, c := range cmds {
			out[i] = noRetryCmd{c}
		}
		return next(ctx, out)
	}
}

type noRetryCmd struct{ goredis.Cmder }

func (noRetryCmd) NoRetry() bool { return true }

// openRedis backs the ephemeral edge with Redis/MemoryDB. spec is the
// server's address, several comma-separated seeds, or a redis:// or
// rediss:// URL (redisSpec). The node asks the server it dialled whether it
// runs in cluster mode (INFO cluster, cluster_enabled:1): if so it builds
// the cluster client seeded with the addresses, else the single-node client.
// A MemoryDB cluster is one configuration endpoint, so the answer is the
// server's, not the number of addresses.
func openRedis(ctx context.Context, spec string) (domain.EphemeralStore, func() error, error) {
	return openRedisPools(ctx, spec, redisPools{}, nil)
}

// openRedisVia is openRedis with the connection's dialer given (nil: the
// client's own), the seam the tests count and cut connections through.
func openRedisVia(ctx context.Context, spec string, dial redisDialer) (domain.EphemeralStore, func() error, error) {
	return openRedisPools(ctx, spec, redisPools{}, dial)
}

// openRedisPools is openRedisVia with the pools' sizes given, a password
// reference read from the process environment.
func openRedisPools(ctx context.Context, spec string, pools redisPools, dial redisDialer) (domain.EphemeralStore, func() error, error) {
	return openRedisSpec(ctx, "ephemeral", spec, nil, pools, dial)
}

// openRedisSpec is the one door to a Redis instance: the ephemeral store's
// and the trace store's both come through it. field names the setting the
// spec came from; lookup is the node's environment (nil: os.LookupEnv), where
// the password reference is read. The store has two clients of one address
// and the same options (redisConn builds them), each with a pool of its own:
// the commands' (every call but a blocking read) and the readers' (the
// blocking reads of the tails), so a command never waits for a connection a
// reader holds (store/redis NewEphemeralStoreWithReaders). Both are closed by
// the closer returned.
func openRedisSpec(ctx context.Context, field, spec string, lookup func(string) (string, bool), pools redisPools, dial redisDialer) (domain.EphemeralStore, func() error, error) {
	pools = pools.withDefaults()
	rs, err := parseRedisSpec(field, spec)
	if err != nil {
		return nil, nil, err
	}
	conn, err := rs.conn(ctx, lookup)
	if err != nil {
		return nil, nil, err
	}
	single := goredis.NewClient(conn.single(pools.Commands, dial))
	pctx, cancel := context.WithTimeout(ctx, redisPingTimeout)
	defer cancel()
	info, err := single.Do(pctx, "INFO", "cluster").Text()
	if err != nil {
		_ = single.Close()
		var reply goredis.Error // an error reply: the server answered and refused
		if errors.As(err, &reply) {
			if m := reply.Error(); strings.HasPrefix(m, "WRONGPASS") || strings.HasPrefix(m, "NOAUTH") || strings.HasPrefix(m, "ERR AUTH") {
				return nil, nil, domain.Invalid("redis refused the user and password this node gave ("+rs.String()+"): check the user and the variable the spec's password_ref names",
					domain.FieldDetail(field, "auth", "the server's reply: "+m))
			}
			// Guessing "single" for a server that would not say would be MOVED
			// on every key of a cluster, so the boot is refused, with the reason.
			return nil, nil, domain.Unavailable("redis refused INFO cluster, which tells a cluster from a single server", reply)
		}
		return nil, nil, domain.Unavailable("redis ping ("+rs.String()+")", err)
	}
	if !strings.Contains(info, "cluster_enabled:1") {
		readers := goredis.NewClient(conn.single(pools.Readers, dial))
		return arborredis.NewEphemeralStoreWithReaders(single, readers, "arbor"), closeBoth(single, readers), nil
	}
	_ = single.Close()
	clusterClient := func(poolSize int) *goredis.ClusterClient {
		cc := goredis.NewClusterClient(conn.cluster(poolSize, dial))
		cc.AddHook(noRetryHook{})
		return cc
	}
	cc, readers := clusterClient(pools.Commands), clusterClient(pools.Readers)
	if err := cc.Ping(pctx).Err(); err != nil {
		_ = cc.Close()
		_ = readers.Close()
		return nil, nil, domain.Unavailable("redis cluster ping ("+rs.String()+")", err)
	}
	return arborredis.NewEphemeralStoreWithReaders(cc, readers, "arbor"), closeBoth(cc, readers), nil
}

// closeBoth closes the commands' client and the readers', in that order, and
// returns what either said.
func closeBoth(commands, readers interface{ Close() error }) func() error {
	return func() error { return errors.Join(commands.Close(), readers.Close()) }
}

// Migrate applies the embedded SQL to the configured Postgres.
func Migrate(ctx context.Context, cfg Config) error {
	url := cfg.Store
	if !isPostgres(url) {
		url = cfg.PostgresURL
	}
	pool, err := postgres.NewPool(ctx, url)
	if err != nil {
		return domain.Unavailable("postgres connect", err)
	}
	defer pool.Close()
	// before anything is applied: a routine or a view an older Arbor made
	// that CREATE OR REPLACE cannot change (its return type, kind, input
	// parameter names, defaults it would remove, a view's columns) is
	// refused by name, with the database to delete, instead of the server's
	// bare error. A file is one Exec, one implicit transaction: a migrate
	// that fails in the middle of it leaves nothing of it applied
	// (TestSchemaRoutine_AMigrateThatFailsMidFileAppliesNothing).
	if err := checkRoutinesBeforeMigrate(ctx, pool); err != nil {
		return err
	}
	return postgres.Migrate(ctx, pool, "")
}
