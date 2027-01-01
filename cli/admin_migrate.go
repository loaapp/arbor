package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
)

// newAdminMigrateCmd is `arbor admin migrate`: the one command that changes a
// database's schema (docs/2026-12-29-design-migrations.md §5). A node only
// connects; it refuses a database that is not at its version and names this
// command.
func newAdminMigrateCmd(cfg *cliConfig) *cobra.Command {
	var plan, check, asJSON, noBackup, contract, offline bool
	var only string
	c := &cobra.Command{
		Use:   "migrate [--plan | --check] [--only store] [--contract] [--offline] [--no-backup --yes] [--json]",
		Short: "Bring the configured database (Postgres, or a SQLite file) to this binary's version",
		Long: `Applies, in order, the migrations this binary has for each store that the
database lacks, and on Postgres the kernel's embedded SQL first. It takes the
migration lock: another migrator, or on SQLite a node holding the file, is
refused (conflict.migrate_running). A node never migrates, at its start or
later; it refuses a database that is not at its version, naming this command
(conflict.schema_behind), one made by a newer Arbor (schema_ahead), one with no
migration history (schema_unversioned) and one whose history is not this
binary's (schema_diverged: run --plan to see it).

  --plan   prints what would be applied, each store with the version the
           database holds and the one this binary has, each step with its kind
           and its SQL, and changes nothing: no table, no lock, no file.
  --check  changes nothing and exits 0 when the database is at this binary's
           version of every store; otherwise it fails with the refusal's code
           (schema_behind, schema_ahead, schema_diverged), which is exit 5,
           the conflict category's like every other conflict; the code is in
           the --json envelope on stderr, for a deploy script that must tell
           behind from ahead.
  --only   limits the run, the plan or the check to one store (kernel,
           catalog, ...). It is for a store's own step, never to skip a store
           the binary requires: a node still refuses a database any store of
           which is behind. (Not --store: that is the root's flag that names
           the database, and a second meaning under the same name would turn
           "arbor --store sqlite:x admin migrate" into an unknown store.)

On SQLite the run first copies the database beside itself, before any step:
<file>.pre-migrate-<from>-<to> (from and to are the number of migrations the
database holds and the binary lists; a name taken gets .2, .3: no backup is
ever replaced or deleted by this command), in the file's own mode, and prints
the path and the way back. The copy needs the file's size (and its WAL's) free
in the same directory; a disk without it refuses the run before a step
(limit.migrate_backup_space, exit 7). Nothing is copied when there is nothing
to apply, or for a database the run itself makes. --no-backup waives the copy,
and only with --yes, since the copy is the undo of a migration; Postgres is
never copied by this command (docs/upgrading.md: back it up first).

A data step (a Go step that rewrites rows in batches, resumable by a cursor kept in
the secret plane) that reads sealed content needs the root key the nodes run
with, --master-key-ref, on a database that seals: without it the run is refused
before any step, conflict.migrate_needs_keys (exit 5), naming the step. A
migration never changes a key or a digest (arbor admin recrypt does).

Applying is not a destructive command, so it takes no --yes of its own: it is up
only (a migration is undone by the previous binary on an expand, or by the
backup), an expand migration keeps the previous binary working, and a deploy
runs it unattended after --plan. --yes belongs to --no-backup alone.

A contract step removes or tightens what the previous release no longer uses,
and raises the database's floor: a node older than the floor is refused and
drains. It is the one step the previous binary cannot survive, so it has its
own flag:

  --contract  applies the contract steps. Without it a run applies each
              store's steps up to its first contract step and reports the rest
              as deferred (the database is still at a version this binary runs
              on). On Postgres the run first lists the nodes registered on the
              database (the fleet's reflection, when the node has a Redis, and
              the nodes' own connections, which name their release) and
              refuses while one is older than the step's floor
              (conflict.migrate_nodes_behind, naming it), or when the nodes
              cannot be listed.
  --offline   for a Postgres fleet that is stopped: lets the run apply the
              migrations of several releases in one go. Without it Postgres
              migrates to the release after the one the database is at, never
              two (conflict.migrate_skips_release names the releases to run
              first). Refused while any node is registered
              (conflict.migrate_nodes_running). SQLite needs no flag for the
              chain: a file has no fleet.

It prints what it applied and ends with the database's versions; --json prints
that as {"applied": [{store, version, name, kind}], "deferred": [{store, version, name, kind}]
(contract steps left for --contract), "stores": [{store, found, wanted}], "backup": "<path>"
(SQLite, when one was made)}, --plan --json as {driver, empty, stores: [{store, found, wanted,
steps: [{version, name, kind, release, floor, sql, deferred?}]}]} and --check --json as {current, stores}.
A failure under --json is the error envelope on stderr.

  arbor admin migrate --plan
  arbor admin migrate --check --json | jq '.stores[] | select(.found != .wanted)'
  arbor admin migrate --only catalog
  arbor admin migrate --plan --contract --json | jq '.stores[].steps[] | select(.kind == "contract")'
  arbor admin migrate --contract
  arbor admin migrate --offline
  arbor admin migrate --no-backup --yes`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if plan && check {
				return domain.Invalid("--plan and --check are exclusive", domain.FieldDetail("check", "exclusive", "--plan prints what would be applied, --check says whether anything would"))
			}
			opts := append([]arbor.MigrateOption{}, cfg.migrateOpts...)
			if noBackup {
				// the backup is the undo of a migration: waiving it is asked for,
				// once, before anything runs
				if plan || check {
					return domain.Invalid("--no-backup applies to a run, not to --plan or --check", domain.FieldDetail("no-backup", "exclusive", "--plan and --check write nothing"))
				}
				if err := confirm(cmd, "apply the migrations with no backup of the database to undo them"); err != nil {
					return err
				}
				opts = append(opts, arbor.WithMigrateNoBackup())
			}
			if only != "" {
				opts = append(opts, arbor.WithMigrateStore(only))
			}
			if contract {
				if check {
					return domain.Invalid("--contract applies to a run or --plan, not to --check", domain.FieldDetail("contract", "exclusive", "--check asks whether the database is at this binary's version"))
				}
				opts = append(opts, arbor.WithMigrateContract())
			}
			if offline {
				if check {
					return domain.Invalid("--offline applies to a run or --plan, not to --check", domain.FieldDetail("offline", "exclusive", "--check asks whether the database is at this binary's version"))
				}
				opts = append(opts, arbor.WithMigrateOffline())
			}
			out := cmd.OutOrStdout()
			switch {
			case plan:
				p, err := arbor.MigratePlan(cmd.Context(), cfg.Config, opts...)
				if err != nil {
					return err
				}
				return emit(out, asJSON, p.View(), func(w io.Writer) error {
					if p.Empty() && !p.HasDeferred() {
						_, err := fmt.Fprintln(w, "nothing to apply")
						return err
					}
					_, err := io.WriteString(w, p.Text())
					return err
				})
			case check:
				p, err := arbor.MigrateCheck(cmd.Context(), cfg.Config, opts...)
				if err != nil {
					return err
				}
				versions := []domain.StoreVersion{}
				for _, s := range p.Stores {
					versions = append(versions, domain.StoreVersion{Store: s.Store, Found: s.Current, Wanted: s.Head, Ahead: s.Ahead, Floor: s.Floor})
				}
				body := struct {
					Current bool                  `json:"current"`
					Stores  []domain.StoreVersion `json:"stores"`
				}{true, versions}
				return emit(out, asJSON, body, func(w io.Writer) error {
					var b strings.Builder
					b.WriteString("the database is at this binary's version\n")
					for _, s := range versions {
						fmt.Fprintf(&b, "%s: version %d\n", s.Store, s.Found)
					}
					_, err := io.WriteString(w, b.String())
					return err
				})
			}
			rep, err := arbor.MigrateReport(cmd.Context(), cfg.Config, opts...)
			if err != nil {
				return err
			}
			return emit(out, asJSON, rep.View(), func(w io.Writer) error {
				_, err := io.WriteString(w, rep.Text())
				return err
			})
		},
	}
	c.Flags().BoolVar(&plan, "plan", false, "print what would be applied and change nothing")
	c.Flags().BoolVar(&check, "check", false, "change nothing; exit 0 when the database is at this binary's version, else fail with schema_behind, schema_ahead or schema_diverged (exit 5)")
	c.Flags().BoolVar(&contract, "contract", false, "also apply the contract steps (they raise the floor: Postgres first checks that no registered node is older than it); without it they are reported as deferred")
	c.Flags().BoolVar(&offline, "offline", false, "Postgres: apply the migrations of several releases in one run, for a stopped fleet (refused while any node is registered)")
	c.Flags().StringVar(&only, "only", "", "limit the run to one store (kernel, catalog, ...), never to skip one the binary requires")
	c.Flags().BoolVar(&noBackup, "no-backup", false, "SQLite: do not copy the database before the first step (needs --yes: the copy is the undo)")
	c.Flags().Bool("yes", false, "confirm --no-backup: the run then has no backup to undo it; without --no-backup it changes nothing")
	addJSONFlag(c, &asJSON, "print the result as JSON (see above); a failure is the error envelope on stderr")
	return c
}
