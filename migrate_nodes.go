package arbor

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
)

// How `arbor admin migrate` sees the nodes on a Postgres database
// (docs/2026-12-29-design-migrations.md §6, wave M6), for the two things it
// asks: is a node older than a contract step's floor still running, and is
// any node running at all (--offline). Two sources, both read, neither
// trusted alone:
//
//   - the fleet's reflection in the ephemeral store (every node writes its
//     own at each ReflectInterval, with the schema release it is; a node that
//     stopped cleanly removed itself and a crashed one expires with the hash's
//     TTL), read when the node has a Redis to read it from;
//   - the connections to the database: a node names its pool
//     `arbor/<schema release>/<node id>` (application_name), so the database
//     itself says who is attached, whatever the ephemeral store holds or
//     lacks. The migrator's own pool is `arbor-migrate` and is not one.
//
// A node is refused only by what it says; one that reports nothing (a
// release older than this scheme) is behind any floor. A fleet that cannot
// be listed is not an empty one: the run fails, unavailable, and the
// operator decides.

// nodeAppPrefix starts the application_name of a node's Postgres pool.
const nodeAppPrefix = "arbor/"

// migrateAppName is the application_name of the pools the migrator opens.
const migrateAppName = "arbor-migrate"

// nodeAppName is the application_name a node's Postgres pool carries:
// arbor/<release>/<node id>, cut to the 63 bytes Postgres keeps.
func nodeAppName(release, nodeID string) string {
	name := nodeAppPrefix + release + "/" + nodeID
	if len(name) > 63 {
		name = name[:63]
	}
	return name
}

// postgresNodes lists the nodes attached to the database by their
// connections' application names.
func postgresNodes(ctx context.Context, pool *pgxpool.Pool) ([]domain.RegisteredNode, error) {
	rows, err := pool.Query(ctx, `SELECT application_name, min(pid)::text, count(*)::int
  FROM pg_stat_activity
 WHERE datname = current_database() AND pid <> pg_backend_pid() AND application_name LIKE 'arbor/%'
 GROUP BY application_name`)
	if err != nil {
		return nil, domain.Unavailable("postgres: list the connections of the nodes", err)
	}
	defer rows.Close()
	var out []domain.RegisteredNode
	for rows.Next() {
		var name, pid string
		var conns int
		if err := rows.Scan(&name, &pid, &conns); err != nil {
			return nil, domain.Unavailable("postgres: list the connections of the nodes", err)
		}
		release, id, _ := strings.Cut(strings.TrimPrefix(name, nodeAppPrefix), "/")
		if id == "" {
			id = "pid " + pid
		}
		out = append(out, domain.RegisteredNode{ID: id, Release: release, Source: "postgres"})
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Unavailable("postgres: list the connections of the nodes", err)
	}
	return out, nil
}

// fleetNodes lists the nodes in the fleet hash of the ephemeral store.
func fleetNodes(ctx context.Context, eph domain.EphemeralStore, clock domain.Clock) ([]domain.RegisteredNode, error) {
	fields, err := eph.HashGetAll(ctx, domain.FleetKey(), clock.Now())
	if err != nil {
		return nil, err
	}
	var out []domain.RegisteredNode
	for id, raw := range fields {
		var r domain.NodeReflection
		n := domain.RegisteredNode{ID: id, Source: "fleet"}
		if err := json.Unmarshal([]byte(raw), &r); err == nil && r.Schema != nil {
			n.Release = r.Schema.Release
		}
		out = append(out, n)
	}
	return out, nil
}

// migrateNodeSource is the nodes `migrate` sees on the Postgres database
// pool holds: the connections, and the fleet's reflection when eph is
// not nil. A node both name is listed once, by the fleet's account.
func migrateNodeSource(pool *pgxpool.Pool, eph domain.EphemeralStore, clock domain.Clock) domain.NodeSource {
	return func(ctx context.Context) ([]domain.RegisteredNode, error) {
		seen := map[string]bool{}
		var out []domain.RegisteredNode
		if eph != nil {
			fleet, err := fleetNodes(ctx, eph, clock)
			if err != nil {
				return nil, err
			}
			for _, n := range fleet {
				seen[n.ID] = true
				out = append(out, n)
			}
		}
		conns, err := postgresNodes(ctx, pool)
		if err != nil {
			return nil, err
		}
		for _, n := range conns {
			if !seen[n.ID] {
				out = append(out, n)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		return out, nil
	}
}
