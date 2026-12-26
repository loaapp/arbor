package cli

import (
	"context"
	"fmt"
	"regexp"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/agentcoreruntime"
	"github.com/loaapp/arbor/domain"
)

// `arbor admin runtime` (docs/agentcore-workspaces.md): the operator's acts on the Amazon Bedrock AgentCore runtime a node's
// workspaces run in. It talks to AWS, not to a node: it signs with the SDK's default credential chain (environment, shared
// profile, SSO, a role), nothing exported, written or printed. The AWS CLI cannot say a runtime's allowed ports, which the
// session address needs; the SDK can.

// runtimeServiceFunc makes the service a command acts through; cliConfig.runtimeService is the tests' seam.
type runtimeServiceFunc func(ctx context.Context, profile, region string) (*agentcoreruntime.Service, error)

// realClock is the wall clock and a sleep that ends with its context.
type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }
func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *cliConfig) runtimeServiceFor(ctx context.Context, cmd *cobra.Command, profile, region string) (*agentcoreruntime.Service, error) {
	var svc *agentcoreruntime.Service
	var err error
	if c.runtimeService != nil {
		svc, err = c.runtimeService(ctx, profile, region)
	} else {
		svc, err = agentcoreruntime.Connect(ctx, realClock{}, profile, region)
	}
	if err != nil {
		return nil, err
	}
	if svc.Progress == nil {
		svc.Progress = func(m string) { fmt.Fprintln(cmd.ErrOrStderr(), "  "+m) }
	}
	return svc, nil
}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

func checkHash(hash string) error {
	if !sha256Hex.MatchString(hash) {
		return domain.Invalid("--hash is the SHA-256 that `arbor admin host bootstrap get` prints: 64 lowercase hex digits",
			domain.FieldDetail("hash", "format", "64 lowercase hex digits"))
	}
	return nil
}

// awsFlags are the flags every leaf takes: the profile and the region the SDK's default chain would otherwise pick.
type awsFlags struct{ profile, region string }

func (f *awsFlags) add(c *cobra.Command) {
	c.Flags().StringVar(&f.profile, "profile", "", "the AWS shared-config profile to sign with (default: the SDK's chain: AWS_PROFILE, the environment, SSO, a role)")
	c.Flags().StringVar(&f.region, "region", "", "the AWS region of the runtime (default: AWS_REGION or the profile's)")
}

// newAdminRuntimeCmd is `arbor admin runtime`. The noun is the one the node's own flags and errors already use for it
// (--coding-agentcore-runtime, `admin host bootstrap get --runtime`): an AgentCore runtime, the machine class a workspace's
// session runs in.
func newAdminRuntimeCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{Use: "runtime", Short: "The operator's AgentCore runtimes: the AWS runtime a node's workspaces run in (add, get, list, set, rm)"}
	c.AddCommand(newRuntimeAddCmd(cfg), newRuntimeGetCmd(cfg), newRuntimeListCmd(cfg), newRuntimeSetCmd(cfg), newRuntimeRmCmd(cfg))
	return c
}

func newRuntimeAddCmd(cfg *cliConfig) *cobra.Command {
	var name, image, role, hash string
	var idle, maxLife, memory int32
	var subnets, groups []string
	var aws awsFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "add --name <name> --image <ecr uri> --role-arn <arn> [--json]",
		Short: "Make an AgentCore runtime and wait until it is ready; print its id and ARN",
		Long: `Makes a runtime from the Workspace image: container image, execution role, the idle
timeout and maximum lifetime of a session, a size, the one allowed port (8000) and
the one request header a session passes (X-Workspace-Token). It waits until the
runtime is ready (about four minutes; the first runtime in a VPC took about ten),
at most 25 minutes, and prints the id and the ARN, which the node's
--coding-agentcore-runtime flag takes.

The runtime's sessions run in a public network unless you give --subnet and
--security-group (each repeatable): then they run in your VPC. Give both or neither;
one without the other is refused before any AWS call. --hash is the bootstrap hash
(` + "`arbor admin host bootstrap get`" + `); left out, the runtime takes no caller until
` + "`arbor admin runtime set --hash`" + ` sets it.

Credentials are the AWS SDK's default chain (--profile, AWS_PROFILE, SSO, a role):
nothing is exported or written.

  arbor admin runtime add --name loa_ws_small --image <account>.dkr.ecr.us-east-1.amazonaws.com/workspace:v1 --role-arn arn:aws:iam::<account>:role/loa-workspace
  arbor admin runtime add --name loa_ws_vpc --image <ecr uri> --role-arn <arn> --subnet subnet-1 --subnet subnet-2 --security-group sg-1 --json | jq -r .arn`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if hash != "" {
				if err := checkHash(hash); err != nil {
					return err
				}
			}
			spec := agentcoreruntime.CreateSpec{Name: name, Image: image, RoleARN: role, IdleSeconds: idle, MaxLifeSeconds: maxLife,
				MemoryMiB: memory, Hash: hash, Subnets: subnets, SecurityGroups: groups}
			if _, err := agentcoreruntime.NetworkConfiguration(subnets, groups); err != nil {
				return err // refused before the AWS configuration is read, let alone a call made
			}
			svc, err := cfg.runtimeServiceFor(cmd.Context(), cmd, aws.profile, aws.region)
			if err != nil {
				return err
			}
			r, err := svc.Create(cmd.Context(), spec)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), r)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "RUNTIME_ID=%s\nRUNTIME_ARN=%s\n", r.ID, r.ARN)
			return err
		},
	}
	f := c.Flags()
	f.StringVar(&name, "name", "", "the runtime's name (required)")
	f.StringVar(&image, "image", "", "the Workspace image's ECR URI (required)")
	f.StringVar(&role, "role-arn", "", "the runtime's execution role (required)")
	f.Int32Var(&idle, "idle", 900, "seconds a session may sit idle before it is stopped")
	f.Int32Var(&maxLife, "max-life", 3600, "seconds a session may live at most")
	f.Int32Var(&memory, "memory-mib", 0, "the runtime's minimum memory in MiB (0: the service's default)")
	f.StringVar(&hash, "hash", "", "the bootstrap hash for WORKSPACE_TOKEN_HASH, from `arbor admin host bootstrap get` (default: a placeholder no node can match)")
	f.StringArrayVar(&subnets, "subnet", nil, "a subnet id for the runtime's VPC (repeatable; needs --security-group)")
	f.StringArrayVar(&groups, "security-group", nil, "a security group id for the runtime's VPC (repeatable; needs --subnet)")
	aws.add(c)
	for _, req := range []string{"name", "image", "role-arn"} {
		_ = c.MarkFlagRequired(req)
	}
	addJSONFlag(c, &asJSON, `print the runtime: {"id", "arn", "name", "status", "network_mode", "allowed_ports", ...}`)
	return c
}

func newRuntimeGetCmd(cfg *cliConfig) *cobra.Command {
	var aws awsFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "get <runtime id> [--json]",
		Short: "Print one AgentCore runtime and its status",
		Long: `Reads one runtime: its id, ARN, name, status (READY, UPDATING, a FAILED state and its
reason), image, role, network (PUBLIC, or VPC with its subnets and security groups),
allowed ports, session timeouts, and whether a bootstrap hash is set. The hash itself
is not printed.

  arbor admin runtime get loa_ws_small-AbC123
  arbor admin runtime get loa_ws_small-AbC123 --json | jq -r .status`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := cfg.runtimeServiceFor(cmd.Context(), cmd, aws.profile, aws.region)
			if err != nil {
				return err
			}
			r, err := svc.Get(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), r)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "id:       %s\narn:      %s\nname:     %s\nstatus:   %s\n", r.ID, r.ARN, r.Name, r.Status)
			if r.Failure != "" {
				fmt.Fprintf(out, "failure:  %s\n", r.Failure)
			}
			fmt.Fprintf(out, "image:    %s\nrole:     %s\nnetwork:  %s\n", r.Image, r.RoleARN, r.NetworkMode)
			if len(r.Subnets) > 0 {
				fmt.Fprintf(out, "subnets:  %v\nsecurity: %v\n", r.Subnets, r.SecurityGroup)
			}
			fmt.Fprintf(out, "ports:    %v\nhash set: %v\n", r.Ports, r.HashSet)
			if r.IdleSeconds != nil && r.MaxLifeSecs != nil {
				fmt.Fprintf(out, "idle:     %ds\nmax life: %ds\n", *r.IdleSeconds, *r.MaxLifeSecs)
			}
			return nil
		},
	}
	aws.add(c)
	addJSONFlag(c, &asJSON, `print the runtime: {"id", "arn", "name", "status", "image", "network_mode", "allowed_ports", "hash_set", ...}`)
	return c
}

func newRuntimeListCmd(cfg *cliConfig) *cobra.Command {
	var aws awsFlags
	var limit int32
	var after string
	var asJSON bool
	c := &cobra.Command{
		Use:   "list [--limit N] [--after <token>] [--json]",
		Short: "List the account's AgentCore runtimes, a page at a time",
		Long: `Lists the runtimes of the account and region: id, name, status and version. A page
ends with the token that continues it, which --after takes (next in --json).

  arbor admin runtime list
  arbor admin runtime list --json | jq -r '.runtimes[] | [.id, .status] | @tsv'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, err := cfg.runtimeServiceFor(cmd.Context(), cmd, aws.profile, aws.region)
			if err != nil {
				return err
			}
			rs, next, err := svc.List(cmd.Context(), limit, after)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), struct {
					Runtimes []agentcoreruntime.Runtime `json:"runtimes"`
					Next     string                     `json:"next,omitempty"`
				}{rs, next})
			}
			out := cmd.OutOrStdout()
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tNAME\tSTATUS\tVERSION")
			for _, r := range rs {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.ID, r.Name, r.Status, r.Version)
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			if next != "" {
				fmt.Fprintf(out, "more: --after %s\n", next)
			}
			return nil
		},
	}
	aws.add(c)
	c.Flags().Int32Var(&limit, "limit", 0, "the most runtimes to list (0: the service's page)")
	c.Flags().StringVar(&after, "after", "", "continue after the page whose next token this is")
	addJSONFlag(c, &asJSON, `print {"runtimes": [...], "next": "<token>"}`)
	return c
}

func newRuntimeSetCmd(cfg *cliConfig) *cobra.Command {
	var hash string
	var aws awsFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "set <runtime id> --hash <sha256> [--json]",
		Short: "Set a runtime's bootstrap hash (WORKSPACE_TOKEN_HASH) and wait until it is ready",
		Long: `Changes the fields the flags give and nothing else: it reads the runtime, puts the
bootstrap hash in its environment, sends the whole configuration back as read (so
the network, ports, timeouts and the rest are kept) and waits until the runtime is
ready, at most 25 minutes. Of the read it drops networkModeConfig.requireServiceS3Endpoint,
which the service reports and refuses back on a runtime made after 2026-06-11.

--hash is what ` + "`arbor admin host bootstrap get --runtime <name>`" + ` prints.

  arbor admin runtime set loa_ws_small-AbC123 --hash "$(arbor admin host bootstrap get --runtime small)"
  arbor admin runtime set loa_ws_small-AbC123 --hash <sha256> --json | jq -r .status`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkHash(hash); err != nil {
				return err
			}
			svc, err := cfg.runtimeServiceFor(cmd.Context(), cmd, aws.profile, aws.region)
			if err != nil {
				return err
			}
			r, err := svc.SetHash(cmd.Context(), args[0], hash)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), r)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "the runtime holds the hash")
			return err
		},
	}
	c.Flags().StringVar(&hash, "hash", "", "the SHA-256 of the runtime's bootstrap secret (required)")
	_ = c.MarkFlagRequired("hash")
	aws.add(c)
	addJSONFlag(c, &asJSON, `print the runtime as it is once ready: {"id", "arn", "status", "hash_set", ...}`)
	return c
}

func newRuntimeRmCmd(cfg *cliConfig) *cobra.Command {
	var aws awsFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "rm <runtime id> --yes [--json]",
		Short: "Delete an AgentCore runtime and wait until it is gone",
		Long: `Deletes the runtime and its sessions, and waits until the service no longer knows it
(at most ten minutes). It cannot be undone: pass --yes.

  arbor admin runtime rm loa_ws_small-AbC123 --yes
  arbor admin runtime rm loa_ws_small-AbC123 --yes --json | jq -r .deleted`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := cfg.runtimeServiceFor(cmd.Context(), cmd, aws.profile, aws.region)
			if err != nil {
				return err
			}
			if err := svc.Delete(cmd.Context(), args[0]); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"deleted": args[0]})
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "deleted")
			return err
		},
	}
	aws.add(c)
	addJSONFlag(c, &asJSON, `print {"deleted": "<runtime id>"}`)
	return destructive(c, func(_ *cobra.Command, args []string) string {
		return "delete AgentCore runtime " + args[0] + " and every session of it"
	})
}
