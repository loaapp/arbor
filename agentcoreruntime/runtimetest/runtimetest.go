// Package runtimetest is a stand-in for the AgentCore control plane, for the tests of what acts on a runtime
// (agentcoreruntime's Service, the CLI's `admin runtime`): one runtime that is made, read, updated and deleted in memory, every
// request kept, and a clock that sleeps by moving itself.
package runtimetest

import (
	"context"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentcorecontrol"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentcorecontrol/types"

	"github.com/loaapp/arbor/agentcoreruntime"
)

// Clock moves only when something sleeps on it.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.now.IsZero() {
		c.now = time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	}
	return c.now
}

func (c *Clock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.Now()
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
	return nil
}

// Fake is the control plane. Current is what a read answers (a test sets it to start from a runtime); a create replaces it.
type Fake struct {
	mu      sync.Mutex
	Current bedrockagentcorecontrol.GetAgentRuntimeOutput
	Created []*bedrockagentcorecontrol.CreateAgentRuntimeInput
	Updated []*bedrockagentcorecontrol.UpdateAgentRuntimeInput
	Deleted []string
	// Calls counts every request of any kind.
	Calls   int
	deleted bool
}

// Service is the service over the fake and a clock of its own.
func (f *Fake) Service() *agentcoreruntime.Service {
	return &agentcoreruntime.Service{API: f, Clock: &Clock{}}
}

func (f *Fake) CreateAgentRuntime(_ context.Context, in *bedrockagentcorecontrol.CreateAgentRuntimeInput, _ ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.CreateAgentRuntimeOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls++
	f.Created = append(f.Created, in)
	f.Current = bedrockagentcorecontrol.GetAgentRuntimeOutput{
		AgentRuntimeName: in.AgentRuntimeName, AgentRuntimeArtifact: in.AgentRuntimeArtifact, RoleArn: in.RoleArn,
		NetworkConfiguration: in.NetworkConfiguration, AllowedPorts: in.AllowedPorts, EnvironmentVariables: in.EnvironmentVariables,
		LifecycleConfiguration: in.LifecycleConfiguration, ProtocolConfiguration: in.ProtocolConfiguration,
		RequestHeaderConfiguration: in.RequestHeaderConfiguration, ResourceConfigurations: in.ResourceConfigurations,
	}
	return &bedrockagentcorecontrol.CreateAgentRuntimeOutput{AgentRuntimeArn: aws.String("arn:aws:bedrock-agentcore:us-east-1:1:runtime/rid"), AgentRuntimeId: aws.String("rid")}, nil
}

func (f *Fake) GetAgentRuntime(_ context.Context, in *bedrockagentcorecontrol.GetAgentRuntimeInput, _ ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.GetAgentRuntimeOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls++
	if f.deleted {
		return nil, &types.ResourceNotFoundException{Message: aws.String("no such runtime")}
	}
	out := f.Current
	out.AgentRuntimeId = in.AgentRuntimeId
	out.AgentRuntimeArn = aws.String("arn:aws:bedrock-agentcore:us-east-1:1:runtime/" + aws.ToString(in.AgentRuntimeId))
	out.Status = types.AgentRuntimeStatusReady
	return &out, nil
}

func (f *Fake) UpdateAgentRuntime(_ context.Context, in *bedrockagentcorecontrol.UpdateAgentRuntimeInput, _ ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.UpdateAgentRuntimeOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls++
	f.Updated = append(f.Updated, in)
	f.Current.EnvironmentVariables = in.EnvironmentVariables
	return &bedrockagentcorecontrol.UpdateAgentRuntimeOutput{}, nil
}

func (f *Fake) DeleteAgentRuntime(_ context.Context, in *bedrockagentcorecontrol.DeleteAgentRuntimeInput, _ ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.DeleteAgentRuntimeOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls++
	f.Deleted = append(f.Deleted, aws.ToString(in.AgentRuntimeId))
	f.deleted = true
	return &bedrockagentcorecontrol.DeleteAgentRuntimeOutput{}, nil
}

func (f *Fake) ListAgentRuntimes(context.Context, *bedrockagentcorecontrol.ListAgentRuntimesInput, ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.ListAgentRuntimesOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls++
	return &bedrockagentcorecontrol.ListAgentRuntimesOutput{
		AgentRuntimes: []types.AgentRuntime{{AgentRuntimeId: aws.String("rid"), AgentRuntimeName: aws.String(aws.ToString(f.Current.AgentRuntimeName)), Status: types.AgentRuntimeStatusReady}},
		NextToken:     aws.String("page2"),
	}, nil
}

// SeedVPC makes the runtime a read finds one in a VPC, as the service reports it: with requireServiceS3Endpoint set, which a
// create never sends.
func (f *Fake) SeedVPC(subnets, groups []string, env map[string]string, roleARN string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Current = bedrockagentcorecontrol.GetAgentRuntimeOutput{
		NetworkConfiguration: &types.NetworkConfiguration{NetworkMode: types.NetworkModeVpc,
			NetworkModeConfig: &types.VpcConfig{Subnets: subnets, SecurityGroups: groups, RequireServiceS3Endpoint: aws.Bool(false)}},
		EnvironmentVariables: env,
		RoleArn:              aws.String(roleARN),
	}
}

// SeedNamed makes the runtime a read finds one called name that allows port 8000.
func (f *Fake) SeedNamed(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Current = bedrockagentcorecontrol.GetAgentRuntimeOutput{
		AgentRuntimeName: aws.String(name),
		AllowedPorts:     []types.AllowedPort{&types.AllowedPortMemberPort{Value: 8000}},
	}
}

// CreatedNetwork is the network mode, subnets and security groups of the last create.
func (f *Fake) CreatedNetwork() (mode string, subnets, groups []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.Created[len(f.Created)-1].NetworkConfiguration
	mode = string(n.NetworkMode)
	if n.NetworkModeConfig != nil {
		subnets, groups = n.NetworkModeConfig.Subnets, n.NetworkModeConfig.SecurityGroups
	}
	return
}

// CreatedIdle is the idle timeout of the last create.
func (f *Fake) CreatedIdle() int32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return aws.ToInt32(f.Created[len(f.Created)-1].LifecycleConfiguration.IdleRuntimeSessionTimeout)
}

// Update is what the last update sent that a test looks at.
func (f *Fake) Update() (env map[string]string, subnets, groups []string, requireS3 *bool, roleARN string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u := f.Updated[len(f.Updated)-1]
	m := u.NetworkConfiguration.NetworkModeConfig
	return u.EnvironmentVariables, m.Subnets, m.SecurityGroups, m.RequireServiceS3Endpoint, aws.ToString(u.RoleArn)
}
