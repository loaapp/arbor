package agentcoreruntime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentcorecontrol"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentcorecontrol/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// fakeClock is a clock that moves only when a test sleeps on it.
type fakeClock struct {
	now    time.Time
	sleeps []time.Duration
}

func (c *fakeClock) Now() time.Time { return c.now }
func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	return nil
}

// stub is the control-plane client: the runtime it holds, what it was sent, and the failures a test arms.
type stub struct {
	created   []*bedrockagentcorecontrol.CreateAgentRuntimeInput
	updated   []*bedrockagentcorecontrol.UpdateAgentRuntimeInput
	deleted   []string
	calls     int
	current   bedrockagentcorecontrol.GetAgentRuntimeOutput
	statuses  []types.AgentRuntimeStatus // what successive reads say; the last repeats
	reads     int
	createErr []error // one per create attempt, then success
	gone      int     // reads after a delete that still find the runtime
	deleting  bool
	listPages [][]types.AgentRuntime
	listIn    []*bedrockagentcorecontrol.ListAgentRuntimesInput
}

func (s *stub) CreateAgentRuntime(_ context.Context, in *bedrockagentcorecontrol.CreateAgentRuntimeInput, _ ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.CreateAgentRuntimeOutput, error) {
	s.calls++
	s.created = append(s.created, in)
	if len(s.createErr) > 0 {
		err := s.createErr[0]
		s.createErr = s.createErr[1:]
		if err != nil {
			return nil, err
		}
	}
	return &bedrockagentcorecontrol.CreateAgentRuntimeOutput{AgentRuntimeArn: aws.String("arn:x"), AgentRuntimeId: aws.String("rid")}, nil
}

func (s *stub) GetAgentRuntime(_ context.Context, in *bedrockagentcorecontrol.GetAgentRuntimeInput, _ ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.GetAgentRuntimeOutput, error) {
	s.calls++
	if s.deleting {
		if s.gone > 0 {
			s.gone--
			return &bedrockagentcorecontrol.GetAgentRuntimeOutput{Status: types.AgentRuntimeStatusDeleting}, nil
		}
		return nil, &types.ResourceNotFoundException{Message: aws.String("no such runtime")}
	}
	out := s.current
	out.AgentRuntimeId = in.AgentRuntimeId
	out.AgentRuntimeArn = aws.String("arn:x")
	out.Status = types.AgentRuntimeStatusReady
	if len(s.statuses) > 0 {
		i := min(s.reads, len(s.statuses)-1)
		out.Status = s.statuses[i]
	}
	s.reads++
	return &out, nil
}

func (s *stub) UpdateAgentRuntime(_ context.Context, in *bedrockagentcorecontrol.UpdateAgentRuntimeInput, _ ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.UpdateAgentRuntimeOutput, error) {
	s.calls++
	s.updated = append(s.updated, in)
	return &bedrockagentcorecontrol.UpdateAgentRuntimeOutput{}, nil
}

func (s *stub) DeleteAgentRuntime(_ context.Context, in *bedrockagentcorecontrol.DeleteAgentRuntimeInput, _ ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.DeleteAgentRuntimeOutput, error) {
	s.calls++
	s.deleted = append(s.deleted, aws.ToString(in.AgentRuntimeId))
	s.deleting = true
	return &bedrockagentcorecontrol.DeleteAgentRuntimeOutput{}, nil
}

func (s *stub) ListAgentRuntimes(_ context.Context, in *bedrockagentcorecontrol.ListAgentRuntimesInput, _ ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.ListAgentRuntimesOutput, error) {
	s.calls++
	s.listIn = append(s.listIn, in)
	i := 0
	if in.NextToken != nil {
		i = int((*in.NextToken)[0] - '0')
	}
	out := &bedrockagentcorecontrol.ListAgentRuntimesOutput{AgentRuntimes: s.listPages[i]}
	if i+1 < len(s.listPages) {
		out.NextToken = aws.String(string(rune('0' + i + 1)))
	}
	return out, nil
}

func service(s *stub) (*Service, *fakeClock) {
	c := &fakeClock{now: time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)}
	return &Service{API: s, Clock: c}, c
}

var base = CreateSpec{Name: "n", Image: "i", RoleARN: "r", IdleSeconds: 900, MaxLifeSeconds: 3600}

func TestCreatePublicByDefault(t *testing.T) {
	s := &stub{}
	svc, _ := service(s)
	r, err := svc.Create(context.Background(), base)
	require.NoError(t, err)
	require.Len(t, s.created, 1)
	in := s.created[0]
	assert.Equal(t, &types.NetworkConfiguration{NetworkMode: types.NetworkModePublic}, in.NetworkConfiguration)
	assert.Equal(t, "rid", r.ID)
	assert.Equal(t, "arn:x", r.ARN)
	assert.Equal(t, "READY", r.Status)
}

func TestCreateSendsWhatTheScriptSent(t *testing.T) {
	s := &stub{}
	svc, _ := service(s)
	spec := base
	spec.MemoryMiB = 8192
	spec.Hash = "h"
	_, err := svc.Create(context.Background(), spec)
	require.NoError(t, err)
	in := s.created[0]
	assert.Equal(t, "n", aws.ToString(in.AgentRuntimeName))
	assert.Equal(t, "r", aws.ToString(in.RoleArn))
	assert.Equal(t, "i", aws.ToString(in.AgentRuntimeArtifact.(*types.AgentRuntimeArtifactMemberContainerConfiguration).Value.ContainerUri))
	assert.Equal(t, types.ServerProtocolMcp, in.ProtocolConfiguration.ServerProtocol)
	assert.Equal(t, []string{"X-Workspace-Token"}, in.RequestHeaderConfiguration.(*types.RequestHeaderConfigurationMemberRequestHeaderAllowlist).Value)
	assert.Equal(t, int32(900), aws.ToInt32(in.LifecycleConfiguration.IdleRuntimeSessionTimeout))
	assert.Equal(t, int32(3600), aws.ToInt32(in.LifecycleConfiguration.MaxLifetime))
	assert.Equal(t, map[string]string{"WORKSPACE_TOKEN_HASH": "h", "WORKSPACE_SETUP": "first_call"}, in.EnvironmentVariables)
	assert.Equal(t, []types.AllowedPort{&types.AllowedPortMemberPort{Value: 8000}}, in.AllowedPorts)
	require.Len(t, in.ResourceConfigurations, 1)
	assert.Equal(t, int32(8192), aws.ToInt32(in.ResourceConfigurations[0].MinimumMemoryInMiB))
}

func TestCreateWithNoHashHoldsThePlaceholderAndNoSizeLeavesTheDefault(t *testing.T) {
	s := &stub{}
	svc, _ := service(s)
	_, err := svc.Create(context.Background(), base)
	require.NoError(t, err)
	assert.Equal(t, Placeholder, s.created[0].EnvironmentVariables["WORKSPACE_TOKEN_HASH"])
	assert.Len(t, Placeholder, 64)
	assert.Empty(t, s.created[0].ResourceConfigurations)
}

func TestCreateInAVPCWithRepeatedFlags(t *testing.T) {
	s := &stub{}
	svc, _ := service(s)
	spec := base
	spec.Subnets = []string{"subnet-1", "subnet-2"}
	spec.SecurityGroups = []string{"sg-1"}
	_, err := svc.Create(context.Background(), spec)
	require.NoError(t, err)
	assert.Equal(t, &types.NetworkConfiguration{NetworkMode: types.NetworkModeVpc,
		NetworkModeConfig: &types.VpcConfig{Subnets: []string{"subnet-1", "subnet-2"}, SecurityGroups: []string{"sg-1"}}}, s.created[0].NetworkConfiguration)
}

func TestOneWithoutTheOtherIsRefusedBeforeAnyAWSCall(t *testing.T) {
	for name, mut := range map[string]func(*CreateSpec){
		"subnet only":         func(c *CreateSpec) { c.Subnets = []string{"subnet-1"} },
		"security group only": func(c *CreateSpec) { c.SecurityGroups = []string{"sg-1"} },
	} {
		t.Run(name, func(t *testing.T) {
			s := &stub{}
			svc, _ := service(s)
			spec := base
			mut(&spec)
			_, err := svc.Create(context.Background(), spec)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, "req.invalid"))
			assert.Contains(t, err.Error(), "needs both")
			assert.Zero(t, s.calls, "AWS reached")
		})
	}
}

func TestCreateAsksAgainWhileTheRoleIsNotKnownYet(t *testing.T) {
	notYet := &types.ValidationException{Message: aws.String("Access denied while validating ECR URI")}
	s := &stub{createErr: []error{notYet, notYet, nil}}
	svc, clock := service(s)
	_, err := svc.Create(context.Background(), base)
	require.NoError(t, err)
	assert.Len(t, s.created, 3)
	assert.Equal(t, []time.Duration{10 * time.Second, 10 * time.Second}, clock.sleeps)
}

func TestCreateGivesUpAfterEighteenTriesAndRefusesOtherValidationAtOnce(t *testing.T) {
	notYet := &types.ValidationException{Message: aws.String("Access denied while validating ECR URI")}
	errs := make([]error, 30)
	for i := range errs {
		errs[i] = notYet
	}
	s := &stub{createErr: errs}
	svc, _ := service(s)
	_, err := svc.Create(context.Background(), base)
	require.Error(t, err)
	assert.Len(t, s.created, 18)

	s = &stub{createErr: []error{&types.ValidationException{Message: aws.String("the name is taken")}}}
	svc, clock := service(s)
	_, err = svc.Create(context.Background(), base)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	assert.Len(t, s.created, 1)
	assert.Empty(t, clock.sleeps)
}

func TestCreateWaitsUntilReadyByTheInjectedClock(t *testing.T) {
	s := &stub{statuses: []types.AgentRuntimeStatus{types.AgentRuntimeStatusCreating, types.AgentRuntimeStatusCreating, types.AgentRuntimeStatusReady}}
	svc, clock := service(s)
	var said []string
	svc.Progress = func(m string) { said = append(said, m) }
	_, err := svc.Create(context.Background(), base)
	require.NoError(t, err)
	assert.Equal(t, []time.Duration{10 * time.Second, 10 * time.Second}, clock.sleeps)
	assert.Equal(t, []string{"created arn:x", "status CREATING after 0s", "status READY after 20s"}, said)
}

func TestAWaitIsBoundedAndAFailureEndsIt(t *testing.T) {
	s := &stub{statuses: []types.AgentRuntimeStatus{types.AgentRuntimeStatusCreating}}
	svc, clock := service(s)
	_, err := svc.Create(context.Background(), base)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable.agentcore_runtime"))
	assert.True(t, domain.IsRetryable(err))
	assert.GreaterOrEqual(t, int64(len(clock.sleeps)), int64(150))
	assert.LessOrEqual(t, len(clock.sleeps), 151)

	s = &stub{statuses: []types.AgentRuntimeStatus{types.AgentRuntimeStatusCreating, types.AgentRuntimeStatusCreateFailed}, current: bedrockagentcorecontrol.GetAgentRuntimeOutput{FailureReason: aws.String("no image")}}
	svc, _ = service(s)
	_, err = svc.Create(context.Background(), base)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "conflict.agentcore_runtime_failed"))
	assert.Contains(t, err.Error(), "no image")
}

func TestAWaitStopsWhenItsContextIsDone(t *testing.T) {
	s := &stub{statuses: []types.AgentRuntimeStatus{types.AgentRuntimeStatusCreating}}
	svc, _ := service(s)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := svc.Create(ctx, base)
	assert.ErrorIs(t, err, context.Canceled)
}

func vpcRead(s3 *bool) bedrockagentcorecontrol.GetAgentRuntimeOutput {
	return bedrockagentcorecontrol.GetAgentRuntimeOutput{
		NetworkConfiguration: &types.NetworkConfiguration{NetworkMode: types.NetworkModeVpc,
			NetworkModeConfig: &types.VpcConfig{Subnets: []string{"subnet-1"}, SecurityGroups: []string{"sg-1"}, RequireServiceS3Endpoint: s3}},
		EnvironmentVariables: map[string]string{"A": "b"},
		RoleArn:              aws.String("r"),
	}
}

func TestSetHashKeepsTheVPCConfiguration(t *testing.T) {
	s := &stub{current: vpcRead(nil)}
	svc, _ := service(s)
	hash := "h"
	for len(hash) < 64 {
		hash += "h"
	}
	r, err := svc.SetHash(context.Background(), "rid", hash)
	require.NoError(t, err)
	require.Len(t, s.updated, 1)
	u := s.updated[0]
	assert.Equal(t, s.current.NetworkConfiguration, u.NetworkConfiguration)
	assert.Equal(t, map[string]string{"A": "b", "WORKSPACE_TOKEN_HASH": hash}, u.EnvironmentVariables)
	assert.Equal(t, "rid", aws.ToString(u.AgentRuntimeId))
	assert.Equal(t, "r", aws.ToString(u.RoleArn))
	assert.Equal(t, "READY", r.Status)
}

// The read reports requireServiceS3Endpoint though create never sent it, and UpdateAgentRuntime refuses the field on a newer
// runtime: the update drops it, and the read's own value is not changed in place.
func TestSetHashDropsTheS3EndpointFlagTheServiceRefusesBack(t *testing.T) {
	for _, v := range []bool{false, true} {
		read := vpcRead(aws.Bool(v))
		s := &stub{current: read}
		svc, _ := service(s)
		_, err := svc.SetHash(context.Background(), "rid", "h")
		require.NoError(t, err)
		assert.Equal(t, &types.NetworkConfiguration{NetworkMode: types.NetworkModeVpc,
			NetworkModeConfig: &types.VpcConfig{Subnets: []string{"subnet-1"}, SecurityGroups: []string{"sg-1"}}}, s.updated[0].NetworkConfiguration)
		require.NotNil(t, read.NetworkConfiguration.NetworkModeConfig.RequireServiceS3Endpoint, "the reply read is not changed in place")
		assert.Equal(t, v, *read.NetworkConfiguration.NetworkModeConfig.RequireServiceS3Endpoint)
	}
}

func TestSetHashSendsBackTheWholeConfigurationAsRead(t *testing.T) {
	cur := vpcRead(nil)
	cur.AgentRuntimeArtifact = &types.AgentRuntimeArtifactMemberContainerConfiguration{Value: types.ContainerConfiguration{ContainerUri: aws.String("img")}}
	cur.AllowedPorts = []types.AllowedPort{&types.AllowedPortMemberPort{Value: 8000}}
	cur.LifecycleConfiguration = &types.LifecycleConfiguration{IdleRuntimeSessionTimeout: aws.Int32(900), MaxLifetime: aws.Int32(3600)}
	cur.ProtocolConfiguration = &types.ProtocolConfiguration{ServerProtocol: types.ServerProtocolMcp}
	cur.RequestHeaderConfiguration = &types.RequestHeaderConfigurationMemberRequestHeaderAllowlist{Value: []string{"X-Workspace-Token"}}
	cur.ResourceConfigurations = []types.ResourceConfiguration{{MinimumMemoryInMiB: aws.Int32(8192)}}
	s := &stub{current: cur}
	svc, _ := service(s)
	_, err := svc.SetHash(context.Background(), "rid", "h")
	require.NoError(t, err)
	u := s.updated[0]
	assert.Equal(t, cur.AgentRuntimeArtifact, u.AgentRuntimeArtifact)
	assert.Equal(t, cur.AllowedPorts, u.AllowedPorts)
	assert.Equal(t, cur.LifecycleConfiguration, u.LifecycleConfiguration)
	assert.Equal(t, cur.ProtocolConfiguration, u.ProtocolConfiguration)
	assert.Equal(t, cur.RequestHeaderConfiguration, u.RequestHeaderConfiguration)
	assert.Equal(t, cur.ResourceConfigurations, u.ResourceConfigurations)
	assert.Nil(t, u.ClientToken)
	assert.Equal(t, "b", cur.EnvironmentVariables["A"])
	assert.NotContains(t, cur.EnvironmentVariables, "WORKSPACE_TOKEN_HASH", "the read's map is not changed in place")
}

func TestSetHashWaitsUntilReady(t *testing.T) {
	s := &stub{current: vpcRead(nil), statuses: []types.AgentRuntimeStatus{types.AgentRuntimeStatusReady, types.AgentRuntimeStatusUpdating, types.AgentRuntimeStatusReady}}
	svc, clock := service(s)
	_, err := svc.SetHash(context.Background(), "rid", "h")
	require.NoError(t, err)
	assert.Equal(t, []time.Duration{10 * time.Second}, clock.sleeps)
}

func TestSetHashOfAnUnknownRuntimeIsNotFound(t *testing.T) {
	svc := &Service{API: &missing{}, Clock: &fakeClock{}}
	_, err := svc.SetHash(context.Background(), "nope", "h")
	assert.True(t, domain.HasCode(err, "not_found.agentcore_runtime"))
}

type missing struct{ stub }

func (missing) GetAgentRuntime(context.Context, *bedrockagentcorecontrol.GetAgentRuntimeInput, ...func(*bedrockagentcorecontrol.Options)) (*bedrockagentcorecontrol.GetAgentRuntimeOutput, error) {
	return nil, &types.ResourceNotFoundException{Message: aws.String("no such runtime")}
}

func TestGetReadsOneRuntime(t *testing.T) {
	cur := vpcRead(nil)
	cur.AgentRuntimeName = aws.String("loa_ws")
	cur.AgentRuntimeArtifact = &types.AgentRuntimeArtifactMemberContainerConfiguration{Value: types.ContainerConfiguration{ContainerUri: aws.String("img")}}
	cur.AllowedPorts = []types.AllowedPort{&types.AllowedPortMemberPort{Value: 8000}}
	cur.EnvironmentVariables = map[string]string{"WORKSPACE_TOKEN_HASH": Placeholder}
	s := &stub{current: cur}
	svc, _ := service(s)
	r, err := svc.Get(context.Background(), "rid")
	require.NoError(t, err)
	assert.Equal(t, Runtime{ID: "rid", ARN: "arn:x", Name: "loa_ws", Status: "READY", RoleARN: "r", Image: "img", NetworkMode: "VPC",
		Subnets: []string{"subnet-1"}, SecurityGroup: []string{"sg-1"}, Ports: []int32{8000}}, r)

	cur.EnvironmentVariables = map[string]string{"WORKSPACE_TOKEN_HASH": "abc"}
	s.current = cur
	r, err = svc.Get(context.Background(), "rid")
	require.NoError(t, err)
	assert.True(t, r.HashSet)
}

func TestListFollowsATokenAndLimit(t *testing.T) {
	s := &stub{listPages: [][]types.AgentRuntime{
		{{AgentRuntimeId: aws.String("a"), AgentRuntimeName: aws.String("na"), Status: types.AgentRuntimeStatusReady}},
		{{AgentRuntimeId: aws.String("b"), AgentRuntimeName: aws.String("nb"), Status: types.AgentRuntimeStatusUpdating}},
	}}
	svc, _ := service(s)
	rs, next, err := svc.List(context.Background(), 1, "")
	require.NoError(t, err)
	require.Len(t, rs, 1)
	assert.Equal(t, "a", rs[0].ID)
	assert.Equal(t, "1", next)
	assert.Equal(t, int32(1), aws.ToInt32(s.listIn[0].MaxResults))
	rs, next, err = svc.List(context.Background(), 0, next)
	require.NoError(t, err)
	assert.Equal(t, "b", rs[0].ID)
	assert.Equal(t, "UPDATING", rs[0].Status)
	assert.Empty(t, next)
	assert.Nil(t, s.listIn[1].MaxResults)
}

func TestDeleteWaitsUntilTheServiceNoLongerKnowsTheRuntime(t *testing.T) {
	s := &stub{gone: 2}
	svc, clock := service(s)
	require.NoError(t, svc.Delete(context.Background(), "rid"))
	assert.Equal(t, []string{"rid"}, s.deleted)
	assert.Equal(t, []time.Duration{10 * time.Second, 10 * time.Second}, clock.sleeps)
}

func TestDeleteGivesUpWhileItIsStillBeingDeleted(t *testing.T) {
	s := &stub{gone: 1 << 20}
	svc, _ := service(s)
	err := svc.Delete(context.Background(), "rid")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable.agentcore_runtime"))
}

func TestAnUnknownErrorIsRetryableAndKeepsItsCause(t *testing.T) {
	boom := errors.New("connection reset")
	err := wrap("x", boom)
	assert.True(t, domain.IsRetryable(err))
	assert.ErrorIs(t, err, boom)
}
