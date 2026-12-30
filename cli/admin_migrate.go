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
	var plan, check, asJSON bool
	var only string
	c := &cobra.Command{
		Use:   "migrate [--plan | --check] [--only store] [--json]",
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

Applying is not a destructive command, so it takes no --yes: it is up only (a
migration is undone by the previous binary on an expand, or by a backup), an
expand migration keeps the previous binary working, and a deploy runs it
unattended after --plan. A step that cannot be undone that way (a contract,
wave M6) will ask for its own flag when it exists.

It prints what it applied and ends with the database's versions; --json prints
that as {"applied": [{store, version, name, kind}], "stores": [{store, found,
wanted}]}, --plan --json as {driver, empty, stores: [{store, found, wanted,
steps: [{version, name, kind, sql}]}]} and --check --json as {current, stores}.
A failure under --json is the error envelope on stderr.

  arbor admin migrate --plan
  arbor admin migrate --check --json | jq '.stores[] | select(.found != .wanted)'
  arbor admin migrate --only catalog`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if plan && check {
				return domain.Invalid("--plan and --check are exclusive", domain.FieldDetail("check", "exclusive", "--plan prints what would be applied, --check says whether anything would"))
			}
			opts := append([]arbor.MigrateOption{}, cfg.migrateOpts...)
			if only != "" {
				opts = append(opts, arbor.WithMigrateStore(only))
			}
			out := cmd.OutOrStdout()
			switch {
			case plan:
				p, err := arbor.MigratePlan(cmd.Context(), cfg.Config, opts...)
				if err != nil {
					return err
				}
				return emit(out, asJSON, p.View(), func(w io.Writer) error {
					if p.Empty() {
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
	c.Flags().StringVar(&only, "only", "", "limit the run to one store (kernel, catalog, ...), never to skip one the binary requires")
	addJSONFlag(c, &asJSON, "print the result as JSON (see above); a failure is the error envelope on stderr")
	return c
}
