package cli

import (
	"fmt"
	"io"
	"net/url"
	"sort"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// newAdminRecryptCmd is `arbor admin recrypt`
// (docs/2026-12-26-design-content-encryption.md, wave C10): the command that
// makes what a scope holds at rest conform to the scope's current keys.
func newAdminRecryptCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{Use: "recrypt", Short: "Re-seal a scope's content under its current key, re-hash it under a replaced digest key, and retire the keys nothing names"}
	c.AddCommand(newAdminRecryptRunCmd(cfg), newAdminRecryptReplaceCmd(cfg), newAdminRecryptStatusCmd(cfg), newAdminRecryptRetireCmd(cfg))
	return c
}

func recryptScopeFlags(c *cobra.Command, app, partition *string) {
	c.Flags().StringVar(app, "app", "", "the app whose content is recrypted (required)")
	c.Flags().StringVar(partition, "partition", "", "the partition of it (default: the app's own scope, outside any partition)")
	_ = c.MarkFlagRequired("app")
}

// recryptLoop calls the run route until the job is done, or waits (the
// settle phase) and goes on, or stops there with noWait.
func recryptLoop(cmd *cobra.Command, cfg *cliConfig, body domain.RecryptCmd, noWait, asJSON bool) error {
	var ans domain.RecryptAnswer
	for {
		if err := cfg.operatorClient(cmd).do(cmd.Context(), "POST", "/v1/admin/recrypt", body, &ans); err != nil {
			return err
		}
		body.Rotate, body.ReplaceDigestKey = false, false
		if ans.Done {
			break
		}
		if !ans.Until.IsZero() {
			if noWait {
				break
			}
			if !asJSON {
				fmt.Fprintf(cmd.ErrOrStderr(), "waiting until %s for the other nodes' key caches\n", ans.Until.Format(time.RFC3339))
			}
			t := time.NewTimer(time.Until(ans.Until) + time.Second)
			select {
			case <-cmd.Context().Done():
				t.Stop()
				return cmd.Context().Err()
			case <-t.C:
			}
		}
	}
	return emit(cmd.OutOrStdout(), asJSON, ans, func(w io.Writer) error { return printRecrypt(w, ans) })
}

func newAdminRecryptRunCmd(cfg *cliConfig) *cobra.Command {
	var app, partition string
	var rotate, noWait, asJSON bool
	var budget int
	c := &cobra.Command{
		Use:   "run --app <app> [--partition <key>] [--rotate] [--budget n] [--no-wait] [--json]",
		Short: "Recrypt a scope: seal everything under the current data key (--rotate makes a new one first)",
		Long: `Works a scope's recrypt job to its end (POST /v1/admin/recrypt, admin:write), a
bounded batch per call: the command calls again until the job is done, or until
it waits for the other nodes' key caches (see below).

A scope is an app, or a partition of it. The job makes the scope's content
conform to its current keys: every sealed value (kernel rows, notes, blobs,
archive files, the modules' rows) is sealed again under the data key's current
version. --rotate makes a new data key version first, so the whole scope moves
to it; a key version that nothing names any more is then destroyed with
'arbor admin recrypt retire'. The digest key, which names every blob and state
document, is replaced by 'arbor admin recrypt replace-digest-key' alone.

After a rotation the job waits (the settle phase) for the other nodes' key
caches to refresh, which takes --content-key-ttl of the nodes (a minute by
default), so none still writes under the old key; the command waits for it and
goes on, or with --no-wait prints where the job stands and stops (run it again
to resume: the job's lease and cursor are kept on the node, a node that stopped
or died is followed by the next call once its lease has lapsed). Two calls
never work one scope: the second is refused (conflict.recrypt_running,
retryable, exit 5). A recrypt of one partition leaves every other scope as it
is. It never prints a key.

Nothing in the ephemeral store is rewritten (its values expire on their own
within the TTL they were written with, and carry no digest of their own). A
node that keeps its rows in memory refuses (unavailable.recrypt_store).

  arbor admin recrypt run --app care --partition acme --rotate
  arbor admin recrypt run --app care --json | jq .totals`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return recryptLoop(cmd, cfg, domain.RecryptCmd{App: app, Partition: partition, Rotate: rotate, Budget: budget}, noWait, asJSON)
		},
	}
	recryptScopeFlags(c, &app, &partition)
	c.Flags().BoolVar(&rotate, "rotate", false, "make the scope's next data key version first, so everything moves to it")
	c.Flags().IntVar(&budget, "budget", 0, "rows one call works (default 500)")
	c.Flags().BoolVar(&noWait, "no-wait", false, "stop at the settle phase instead of waiting for it")
	addJSONFlag(c, &asJSON, "print the last answer as JSON: {scope, plan, phase, done, until?, read, changed, swept, totals}")
	return c
}

func newAdminRecryptReplaceCmd(cfg *cliConfig) *cobra.Command {
	var app, partition string
	var rotate, noWait, asJSON bool
	var budget int
	c := &cobra.Command{
		Use:   "replace-digest-key --app <app> [--partition <key>] [--rotate] --yes [--budget n] [--no-wait] [--json]",
		Short: "Make the scope's next digest key generation and re-hash everything under it",
		Long: `Replaces a scope's digest key (POST /v1/admin/recrypt with replace_digest_key,
admin:write): the key that names every blob and state document. This is the
only command that ever does. It makes the scope's next digest generation and
re-hashes the scope under it: each blob moves to its new name, and every row,
note, archive and sealed text that names one follows it. It rewrites every ref
of the scope and cannot be undone (the old generation is destroyed only by
'arbor admin recrypt retire --digest-generation', once nothing names it), so it
takes --yes. The job runs like 'recrypt run' (the same lease, cursor, settle
phase and waits); --rotate also moves the scope to a new data key version.

  arbor admin recrypt replace-digest-key --app care --partition acme --yes
  arbor admin recrypt replace-digest-key --app care --rotate --yes --json | jq .totals`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return recryptLoop(cmd, cfg, domain.RecryptCmd{App: app, Partition: partition, Rotate: rotate, ReplaceDigestKey: true, Budget: budget}, noWait, asJSON)
		},
	}
	recryptScopeFlags(c, &app, &partition)
	c.Flags().BoolVar(&rotate, "rotate", false, "also make the scope's next data key version first")
	c.Flags().IntVar(&budget, "budget", 0, "rows one call works (default 500)")
	c.Flags().BoolVar(&noWait, "no-wait", false, "stop at the settle phase instead of waiting for it")
	addJSONFlag(c, &asJSON, "print the last answer as JSON: {scope, plan, phase, done, until?, read, changed, swept, totals}")
	destructive(c, func(_ *cobra.Command, _ []string) string {
		return "replace the digest key of " + scopeLabel(domain.RecryptScope{App: app, Partition: partition}) + " and rename every blob and ref under it"
	})
	return c
}

func printRecrypt(w io.Writer, a domain.RecryptAnswer) error {
	state := a.Phase
	if a.Done {
		state = "done"
	}
	fmt.Fprintf(w, "recrypt of %s: %s (data key version %d, digest generation %d)\n", scopeLabel(a.Scope), state, a.Plan.Version, a.Plan.Digest)
	if !a.Until.IsZero() && !a.Done {
		fmt.Fprintf(w, "waiting for the other nodes' key caches until %s: run it again then\n", a.Until.Format(time.RFC3339))
	}
	planes := make([]string, 0, len(a.Totals))
	for p := range a.Totals {
		planes = append(planes, p)
	}
	sort.Strings(planes)
	for _, p := range planes {
		t := a.Totals[p]
		fmt.Fprintf(w, "  %-12s read %d, changed %d, swept %d\n", p, t.Read, t.Changed, t.Swept)
	}
	return nil
}

func scopeLabel(s domain.RecryptScope) string {
	if s.Partition != "" {
		return s.App + "/" + s.Partition
	}
	return s.App
}

func newAdminRecryptStatusCmd(cfg *cliConfig) *cobra.Command {
	var app, partition string
	var asJSON bool
	c := &cobra.Command{
		Use:   "status --app <app> [--partition <key>] [--json]",
		Short: "Show a scope's recrypt job and what the scope holds at rest, by key version and digest generation",
		Long: `Shows the scope's job, if one is unfinished, and counts what the scope holds at
rest (GET /v1/admin/recrypt, admin:read): the sealed values by the data key
version that sealed them and the blobs by the digest generation that names
them. It reads the scope's content to count it, so on a large scope it takes as
long as a recrypt's walk, and it changes nothing. A key version or generation
with a count of 0 may be retired; one with a count above 0 is refused.

  arbor admin recrypt status --app care --partition acme
  arbor admin recrypt status --app care --json | jq .held.versions`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			q := url.Values{"app": {app}}
			if partition != "" {
				q.Set("partition", partition)
			}
			var st domain.RecryptStatus
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "GET", "/v1/admin/recrypt?"+q.Encode(), nil, &st); err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), asJSON, st, func(w io.Writer) error {
				fmt.Fprintf(w, "%s: data key version %d, digest generation %d\n", scopeLabel(st.Scope), st.Keys.Version, st.Keys.Digest)
				if st.Job != nil {
					fmt.Fprintf(w, "an unfinished job: phase %s, pass %d\n", st.Job.Phase, st.Job.Pass)
				}
				for _, v := range sortedCounts(st.Held.Versions) {
					fmt.Fprintf(w, "  sealed under version %d: %d\n", v, st.Held.Versions[v])
				}
				for _, g := range sortedCounts(st.Held.Digests) {
					fmt.Fprintf(w, "  named by generation %d: %d blobs\n", g, st.Held.Digests[g])
				}
				if st.Held.Unreadable > 0 {
					fmt.Fprintf(w, "  %d values do not open\n", st.Held.Unreadable)
				}
				return nil
			})
		},
	}
	recryptScopeFlags(c, &app, &partition)
	addJSONFlag(c, &asJSON, jsonAsIs)
	return c
}

func sortedCounts(m map[int]int64) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}

func newAdminRecryptRetireCmd(cfg *cliConfig) *cobra.Command {
	var app, partition string
	var version, digest int
	var asJSON bool
	c := &cobra.Command{
		Use:   "retire --app <app> [--partition <key>] (--version n | --digest-generation n) --yes [--json]",
		Short: "Destroy a data key version, or a digest generation, that nothing at rest names",
		Long: `Destroys one data key version, or one digest key generation, of a scope
(POST /v1/admin/recrypt/retire, admin:write), once a recrypt has moved
everything off it: the command counts what the scope still holds under it (as
'status' does) and refuses with conflict.recrypt_in_use (exit 5) while anything
does, the current version or generation always. A destroyed key cannot be made
again: whatever was left sealed under it is gone. A key source that cannot
destroy one version (it destroys whole scopes only) refuses with
unavailable.recrypt_store.

  arbor admin recrypt retire --app care --partition acme --version 1 --yes
  arbor admin recrypt retire --app care --digest-generation 1 --yes --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			body := domain.RetireCmd{App: app, Partition: partition, Version: version, Digest: digest}
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "POST", "/v1/admin/recrypt/retire", body, nil); err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), asJSON, map[string]any{"app": app, "partition": partition, "version": version, "digest_generation": digest, "retired": true}, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "retired from %s\n", scopeLabel(domain.RecryptScope{App: app, Partition: partition}))
				return err
			})
		},
	}
	recryptScopeFlags(c, &app, &partition)
	c.Flags().IntVar(&version, "version", 0, "the data key version to destroy")
	c.Flags().IntVar(&digest, "digest-generation", 0, "the digest key generation to destroy")
	addJSONFlag(c, &asJSON, `print {app, partition, version, digest_generation, "retired": true}`)
	destructive(c, func(_ *cobra.Command, _ []string) string {
		if digest != 0 {
			return fmt.Sprintf("destroy digest key generation %d of %s", digest, scopeLabel(domain.RecryptScope{App: app, Partition: partition}))
		}
		return fmt.Sprintf("destroy data key version %d of %s", version, scopeLabel(domain.RecryptScope{App: app, Partition: partition}))
	})
	return c
}
