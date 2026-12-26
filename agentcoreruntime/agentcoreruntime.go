// Package agentcoreruntime makes, reads, changes and deletes the Amazon Bedrock AgentCore runtime a node's workspaces run in
// (docs/agentcore-workspaces.md): the operator's side of the backend that module/coding/provision/agentcore uses. It is what
// `arbor admin runtime` calls, over the SDK's control-plane client (service/bedrockagentcorecontrol), which can say a runtime's
// allowed ports where the AWS CLI cannot.
//
// The control-plane client is reached through the small API interface, which the SDK's client satisfies and a test stubs. The
// clock is injected too: a wait for a runtime to be ready is bounded by it and sleeps through it, so tests never wait.
package agentcoreruntime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentcorecontrol"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentcorecontrol/types"

	"github.com/loaapp/arbor/domain"
)

// API is the part of the SDK's control-plane client this package calls.
type API interface {
	CreateAgentRuntime(ctx context.Context, in *bedrockagentcorecontrol.CreateAgentRuntimeInput, opts ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.CreateAgentRuntimeOutput, error)
	GetAgentRuntime(ctx context.Context, in *bedrockagentcorecontrol.GetAgentRuntimeInput, opts ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.GetAgentRuntimeOutput, error)
	UpdateAgentRuntime(ctx context.Context, in *bedrockagentcorecontrol.UpdateAgentRuntimeInput, opts ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.UpdateAgentRuntimeOutput, error)
	DeleteAgentRuntime(ctx context.Context, in *bedrockagentcorecontrol.DeleteAgentRuntimeInput, opts ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.DeleteAgentRuntimeOutput, error)
	ListAgentRuntimes(ctx context.Context, in *bedrockagentcorecontrol.ListAgentRuntimesInput, opts ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.ListAgentRuntimesOutput, error)
}

// Clock is the time a wait is measured and slept in.
type Clock interface {
	Now() time.Time
	// Sleep returns after d, or at once with the context's error.
	Sleep(ctx context.Context, d time.Duration) error
}

const (
	// TokenHashName is the environment variable of a runtime that holds the SHA-256 of its bootstrap secret.
	TokenHashName = "WORKSPACE_TOKEN_HASH"
	// Placeholder is the hash of nothing a node can make: a runtime made with no hash takes no caller until the hash is set.
	Placeholder = "0000000000000000000000000000000000000000000000000000000000000000"
	// TokenHeader is the one request header a session passes through.
	TokenHeader = "X-Workspace-Token"
	// Port is the port the Workspace daemon listens on, the one a runtime allows.
	Port = 8000

	pollEvery     = 10 * time.Second
	readyWithin   = 25 * time.Minute
	goneWithin    = 10 * time.Minute
	roleRetries   = 18
	roleRetryWait = 10 * time.Second
)

// Service acts on the runtimes of one account and region.
type Service struct {
	API   API
	Clock Clock
	// Progress, when set, is told each change of status while a wait runs.
	Progress func(string)
}

func (s *Service) say(format string, a ...any) {
	if s.Progress != nil {
		s.Progress(fmt.Sprintf(format, a...))
	}
}

// CreateSpec is what a new runtime is made from.
type CreateSpec struct {
	Name, Image, RoleARN string
	IdleSeconds          int32 // idle runtime session timeout
	MaxLifeSeconds       int32 // maximum lifetime of a session
	MemoryMiB            int32 // minimum memory; 0 leaves the service's default
	Hash                 string
	Subnets              []string
	SecurityGroups       []string
}

// Runtime is a runtime as it is read.
type Runtime struct {
	ID            string   `json:"id"`
	ARN           string   `json:"arn"`
	Name          string   `json:"name"`
	Status        string   `json:"status"`
	Version       string   `json:"version,omitempty"`
	Image         string   `json:"image,omitempty"`
	RoleARN       string   `json:"role_arn,omitempty"`
	NetworkMode   string   `json:"network_mode,omitempty"`
	Subnets       []string `json:"subnets,omitempty"`
	SecurityGroup []string `json:"security_groups,omitempty"`
	Ports         []int32  `json:"allowed_ports,omitempty"`
	IdleSeconds   *int32   `json:"idle_seconds,omitempty"`
	MaxLifeSecs   *int32   `json:"max_life_seconds,omitempty"`
	HashSet       bool     `json:"hash_set"`
	Failure       string   `json:"failure_reason,omitempty"`
}

// NetworkConfiguration is the network a runtime's sessions run in: PUBLIC with neither subnets nor security groups, VPC with
// both. One without the other is refused here, before any AWS call.
func NetworkConfiguration(subnets, groups []string) (*types.NetworkConfiguration, error) {
	if (len(subnets) == 0) != (len(groups) == 0) {
		got := "--subnet only"
		var details []domain.Detail
		field := "subnet"
		if len(subnets) == 0 {
			got, field = "--security-group only", "security-group"
		}
		details = append(details, domain.FieldDetail(field, "required_together", "give --subnet and --security-group together, or neither"))
		return nil, domain.Invalid("a runtime in a VPC needs both --subnet and --security-group (give each at least once), or neither for a public runtime: got "+got, details...)
	}
	if len(subnets) == 0 {
		return &types.NetworkConfiguration{NetworkMode: types.NetworkModePublic}, nil
	}
	return &types.NetworkConfiguration{
		NetworkMode:       types.NetworkModeVpc,
		NetworkModeConfig: &types.VpcConfig{Subnets: subnets, SecurityGroups: groups},
	}, nil
}

// Create makes a runtime and waits until it is ready.
func (s *Service) Create(ctx context.Context, spec CreateSpec) (Runtime, error) {
	network, err := NetworkConfiguration(spec.Subnets, spec.SecurityGroups) // refused before any AWS call
	if err != nil {
		return Runtime{}, err
	}
	hash := spec.Hash
	if hash == "" {
		hash = Placeholder
	}
	in := &bedrockagentcorecontrol.CreateAgentRuntimeInput{
		AgentRuntimeName:           aws.String(spec.Name),
		AgentRuntimeArtifact:       &types.AgentRuntimeArtifactMemberContainerConfiguration{Value: types.ContainerConfiguration{ContainerUri: aws.String(spec.Image)}},
		RoleArn:                    aws.String(spec.RoleARN),
		NetworkConfiguration:       network,
		ProtocolConfiguration:      &types.ProtocolConfiguration{ServerProtocol: types.ServerProtocolMcp},
		RequestHeaderConfiguration: &types.RequestHeaderConfigurationMemberRequestHeaderAllowlist{Value: []string{TokenHeader}},
		LifecycleConfiguration:     &types.LifecycleConfiguration{IdleRuntimeSessionTimeout: aws.Int32(spec.IdleSeconds), MaxLifetime: aws.Int32(spec.MaxLifeSeconds)},
		EnvironmentVariables:       map[string]string{TokenHashName: hash, "WORKSPACE_SETUP": "first_call"},
		AllowedPorts:               []types.AllowedPort{&types.AllowedPortMemberPort{Value: Port}},
	}
	if spec.MemoryMiB > 0 {
		in.ResourceConfigurations = []types.ResourceConfiguration{{MinimumMemoryInMiB: aws.Int32(spec.MemoryMiB)}}
	}
	var out *bedrockagentcorecontrol.CreateAgentRuntimeOutput
	// a role made a moment ago is not yet known everywhere: the service says it cannot pull the image, and is asked again
	for attempt := 0; ; attempt++ {
		out, err = s.API.CreateAgentRuntime(ctx, in)
		if err == nil {
			break
		}
		if !roleNotKnownYet(err) || attempt >= roleRetries-1 {
			return Runtime{}, wrap("create the runtime", err)
		}
		s.say("the role is not known to the service yet; trying again in %d s", int(roleRetryWait/time.Second))
		if err := s.Clock.Sleep(ctx, roleRetryWait); err != nil {
			return Runtime{}, err
		}
	}
	id := aws.ToString(out.AgentRuntimeId)
	s.say("created %s", aws.ToString(out.AgentRuntimeArn))
	r, err := s.waitReady(ctx, id)
	if err != nil {
		return Runtime{}, err
	}
	return r, nil
}

func roleNotKnownYet(err error) bool {
	var v *types.ValidationException
	return errors.As(err, &v) && strings.Contains(err.Error(), "Access denied while validating ECR")
}

// Get reads one runtime.
func (s *Service) Get(ctx context.Context, id string) (Runtime, error) {
	out, err := s.API.GetAgentRuntime(ctx, &bedrockagentcorecontrol.GetAgentRuntimeInput{AgentRuntimeId: aws.String(id)})
	if err != nil {
		return Runtime{}, wrap("read runtime "+id, err)
	}
	return fromGet(out), nil
}

// List reads a page of runtimes (limit 0: the service's default) from the token a page gave, and returns the token of the
// next page, empty on the last. The summaries carry no network or environment: Get does.
func (s *Service) List(ctx context.Context, limit int32, after string) ([]Runtime, string, error) {
	in := &bedrockagentcorecontrol.ListAgentRuntimesInput{}
	if limit > 0 {
		in.MaxResults = aws.Int32(limit)
	}
	if after != "" {
		in.NextToken = aws.String(after)
	}
	out, err := s.API.ListAgentRuntimes(ctx, in)
	if err != nil {
		return nil, "", wrap("list runtimes", err)
	}
	rs := make([]Runtime, 0, len(out.AgentRuntimes))
	for _, a := range out.AgentRuntimes {
		rs = append(rs, Runtime{ID: aws.ToString(a.AgentRuntimeId), ARN: aws.ToString(a.AgentRuntimeArn), Name: aws.ToString(a.AgentRuntimeName),
			Status: string(a.Status), Version: aws.ToString(a.AgentRuntimeVersion)})
	}
	return rs, aws.ToString(out.NextToken), nil
}

// SetHash puts the bootstrap hash in the runtime's environment and waits until it is ready. UpdateAgentRuntime takes the whole
// configuration: this sends back the current one as read, with the one change.
func (s *Service) SetHash(ctx context.Context, id, hash string) (Runtime, error) {
	cur, err := s.API.GetAgentRuntime(ctx, &bedrockagentcorecontrol.GetAgentRuntimeInput{AgentRuntimeId: aws.String(id)})
	if err != nil {
		return Runtime{}, wrap("read runtime "+id, err)
	}
	in := UpdateFrom(cur)
	env := make(map[string]string, len(cur.EnvironmentVariables)+1)
	for k, v := range cur.EnvironmentVariables {
		env[k] = v
	}
	env[TokenHashName] = hash
	in.EnvironmentVariables = env
	if _, err := s.API.UpdateAgentRuntime(ctx, in); err != nil {
		return Runtime{}, wrap("update runtime "+id, err)
	}
	return s.waitReady(ctx, id)
}

// UpdateFrom is the update that changes nothing: a runtime's configuration as read, sent back. The read reports
// networkModeConfig.requireServiceS3Endpoint though a create never sent it, and the service refuses it back on a runtime made
// after 2026-06-11, changed or not: it is dropped. The read's own value is not changed in place.
func UpdateFrom(cur *bedrockagentcorecontrol.GetAgentRuntimeOutput) *bedrockagentcorecontrol.UpdateAgentRuntimeInput {
	in := &bedrockagentcorecontrol.UpdateAgentRuntimeInput{
		AgentRuntimeId:                cur.AgentRuntimeId,
		AgentRuntimeArtifact:          cur.AgentRuntimeArtifact,
		RoleArn:                       cur.RoleArn,
		AllowedPorts:                  cur.AllowedPorts,
		AuthorizerConfiguration:       cur.AuthorizerConfiguration,
		CapacityProviderConfiguration: cur.CapacityProviderConfiguration,
		CpuConfigurations:             cur.CpuConfigurations,
		Description:                   cur.Description,
		EnvironmentVariables:          cur.EnvironmentVariables,
		FilesystemConfigurations:      cur.FilesystemConfigurations,
		HooksConfiguration:            cur.HooksConfiguration,
		LifecycleConfiguration:        cur.LifecycleConfiguration,
		MetadataConfiguration:         cur.MetadataConfiguration,
		PlatformVersion:               cur.PlatformVersion,
		ProtocolConfiguration:         cur.ProtocolConfiguration,
		RequestHeaderConfiguration:    cur.RequestHeaderConfiguration,
		ResourceConfigurations:        cur.ResourceConfigurations,
		WorkloadIdentityTemplateArn:   cur.WorkloadIdentityTemplateArn,
	}
	if n := cur.NetworkConfiguration; n != nil {
		c := *n
		if n.NetworkModeConfig != nil {
			m := *n.NetworkModeConfig
			m.RequireServiceS3Endpoint = nil
			c.NetworkModeConfig = &m
		}
		in.NetworkConfiguration = &c
	}
	return in
}

// Delete deletes a runtime and waits until the service no longer knows it.
func (s *Service) Delete(ctx context.Context, id string) error {
	if _, err := s.API.DeleteAgentRuntime(ctx, &bedrockagentcorecontrol.DeleteAgentRuntimeInput{AgentRuntimeId: aws.String(id)}); err != nil {
		return wrap("delete runtime "+id, err)
	}
	deadline := s.Clock.Now().Add(goneWithin)
	for {
		_, err := s.API.GetAgentRuntime(ctx, &bedrockagentcorecontrol.GetAgentRuntimeInput{AgentRuntimeId: aws.String(id)})
		var nf *types.ResourceNotFoundException
		if errors.As(err, &nf) {
			return nil
		}
		if err != nil {
			return wrap("read runtime "+id, err)
		}
		if !s.Clock.Now().Before(deadline) {
			return domain.New("unavailable.agentcore_runtime", "the runtime is still being deleted after "+goneWithin.String()).WithRetryable(true)
		}
		if err := s.Clock.Sleep(ctx, pollEvery); err != nil {
			return err
		}
	}
}

// waitReady polls until the runtime is READY, bounded by the clock.
func (s *Service) waitReady(ctx context.Context, id string) (Runtime, error) {
	start := s.Clock.Now()
	last := ""
	for {
		out, err := s.API.GetAgentRuntime(ctx, &bedrockagentcorecontrol.GetAgentRuntimeInput{AgentRuntimeId: aws.String(id)})
		if err != nil {
			return Runtime{}, wrap("read runtime "+id, err)
		}
		status := string(out.Status)
		if status != last {
			s.say("status %s after %ds", status, int(s.Clock.Now().Sub(start)/time.Second))
			last = status
		}
		if out.Status == types.AgentRuntimeStatusReady {
			return fromGet(out), nil
		}
		if strings.HasSuffix(status, "FAILED") {
			return Runtime{}, domain.New("conflict.agentcore_runtime_failed", "the runtime failed ("+status+"): "+aws.ToString(out.FailureReason))
		}
		if s.Clock.Now().Sub(start) >= readyWithin {
			return Runtime{}, domain.New("unavailable.agentcore_runtime", "the runtime was not ready in "+readyWithin.String()+" (status "+status+"); read it again with arbor admin runtime get "+id).WithRetryable(true)
		}
		if err := s.Clock.Sleep(ctx, pollEvery); err != nil {
			return Runtime{}, err
		}
	}
}

func fromGet(o *bedrockagentcorecontrol.GetAgentRuntimeOutput) Runtime {
	r := Runtime{
		ID: aws.ToString(o.AgentRuntimeId), ARN: aws.ToString(o.AgentRuntimeArn), Name: aws.ToString(o.AgentRuntimeName),
		Status: string(o.Status), Version: aws.ToString(o.AgentRuntimeVersion), RoleARN: aws.ToString(o.RoleArn),
		Failure: aws.ToString(o.FailureReason),
	}
	if c, ok := o.AgentRuntimeArtifact.(*types.AgentRuntimeArtifactMemberContainerConfiguration); ok {
		r.Image = aws.ToString(c.Value.ContainerUri)
	}
	if n := o.NetworkConfiguration; n != nil {
		r.NetworkMode = string(n.NetworkMode)
		if n.NetworkModeConfig != nil {
			r.Subnets, r.SecurityGroup = n.NetworkModeConfig.Subnets, n.NetworkModeConfig.SecurityGroups
		}
	}
	for _, p := range o.AllowedPorts {
		if m, ok := p.(*types.AllowedPortMemberPort); ok {
			r.Ports = append(r.Ports, m.Value)
		}
	}
	if l := o.LifecycleConfiguration; l != nil {
		r.IdleSeconds, r.MaxLifeSecs = l.IdleRuntimeSessionTimeout, l.MaxLifetime
	}
	h, ok := o.EnvironmentVariables[TokenHashName]
	r.HashSet = ok && h != "" && h != Placeholder
	return r
}

// wrap turns the service's error into the CLI's: a runtime the service does not know is not_found, a request it refuses is
// req.invalid, and a context's own error passes through.
func wrap(what string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var nf *types.ResourceNotFoundException
	var v *types.ValidationException
	switch {
	case errors.As(err, &nf):
		return domain.New("not_found.agentcore_runtime", "could not "+what+": "+nf.ErrorMessage()).WithCause(err)
	case errors.As(err, &v):
		return domain.New("req.invalid.agentcore", "could not "+what+": "+v.ErrorMessage()).WithCause(err)
	}
	return domain.New("unavailable.agentcore", "could not "+what+": "+err.Error()).WithRetryable(true).WithCause(err)
}

// Connect is the Service over the SDK's client, in the region (empty: the default chain's) and under the profile (empty: the
// default chain's), with the SDK's default credential chain: environment, shared profile, SSO, a container or instance role.
// Nothing is exported, written or printed.
func Connect(ctx context.Context, clock Clock, profile, region string) (*Service, error) {
	api, err := NewClient(ctx, profile, region)
	if err != nil {
		return nil, err
	}
	return &Service{API: api, Clock: clock}, nil
}
