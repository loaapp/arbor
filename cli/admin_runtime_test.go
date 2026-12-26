package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/agentcoreruntime"
	"github.com/loaapp/arbor/agentcoreruntime/runtimetest"
)

const testHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// runRuntime runs `arbor admin runtime <args>` over a fake control plane and returns its stdout, stderr and exit code.
func runRuntime(t *testing.T, f *runtimetest.Fake, args ...string) (string, string, int) {
	t.Helper()
	var profile, region string
	cfg := &cliConfig{runtimeService: func(_ context.Context, p, r string) (*agentcoreruntime.Service, error) {
		profile, region = p, r
		return f.Service(), nil
	}}
	root := rootOf(cfg)
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	code := execute(context.Background(), root, append([]string{"admin", "runtime"}, args...), &stderr)
	if profile != "" || region != "" {
		fmt.Fprintf(&stderr, "profile=%s region=%s", profile, region)
	}
	return stdout.String(), stderr.String(), code
}

func TestRuntimeAddPrintsTheIDAndARN(t *testing.T) {
	f := &runtimetest.Fake{}
	out, errOut, code := runRuntime(t, f, "add", "--name", "n", "--image", "i", "--role-arn", "r", "--subnet", "s1", "--subnet", "s2", "--security-group", "g1")
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, "RUNTIME_ID=rid\nRUNTIME_ARN=arn:aws:bedrock-agentcore:us-east-1:1:runtime/rid\n", out)
	assert.Contains(t, errOut, "status READY")
	require.Len(t, f.Created, 1)
	mode, subnets, groups := f.CreatedNetwork()
	assert.Equal(t, "VPC", mode)
	assert.Equal(t, []string{"s1", "s2"}, subnets)
	assert.Equal(t, []string{"g1"}, groups)
	assert.Equal(t, int32(900), f.CreatedIdle())
}

func TestRuntimeAddJSONGivesBoth(t *testing.T) {
	f := &runtimetest.Fake{}
	out, errOut, code := runRuntime(t, f, "add", "--name", "n", "--image", "i", "--role-arn", "r", "--json")
	require.Equal(t, 0, code, errOut)
	var got struct{ ID, ARN, Status, NetworkMode string }
	require.NoError(t, json.Unmarshal([]byte(out), &struct {
		ID          *string `json:"id"`
		ARN         *string `json:"arn"`
		Status      *string `json:"status"`
		NetworkMode *string `json:"network_mode"`
	}{&got.ID, &got.ARN, &got.Status, &got.NetworkMode}))
	assert.Equal(t, "rid", got.ID)
	assert.Equal(t, "arn:aws:bedrock-agentcore:us-east-1:1:runtime/rid", got.ARN)
	assert.Equal(t, "READY", got.Status)
	assert.Equal(t, "PUBLIC", got.NetworkMode)
}

func TestRuntimeAddRefusesOneOfTheVPCFlagsBeforeAnyAWSCall(t *testing.T) {
	for _, extra := range [][]string{{"--subnet", "s1"}, {"--security-group", "g1"}} {
		f := &runtimetest.Fake{}
		called := false
		cfg := &cliConfig{runtimeService: func(context.Context, string, string) (*agentcoreruntime.Service, error) {
			called = true
			return f.Service(), nil
		}}
		root := rootOf(cfg)
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		code := execute(context.Background(), root, append([]string{"admin", "runtime", "add", "--name", "n", "--image", "i", "--role-arn", "r"}, extra...), &stderr)
		assert.Equal(t, 2, code, stderr.String())
		assert.Contains(t, stderr.String(), "needs both")
		assert.False(t, called, "the AWS configuration was read")
		assert.Zero(t, f.Calls, "AWS reached")
	}
}

func TestRuntimeAddRefusesABadHashAndNeedsItsRequiredFlags(t *testing.T) {
	f := &runtimetest.Fake{}
	_, errOut, code := runRuntime(t, f, "add", "--name", "n", "--image", "i", "--role-arn", "r", "--hash", "nope")
	assert.Equal(t, 2, code, errOut)
	_, _, code = runRuntime(t, f, "add", "--name", "n")
	assert.NotZero(t, code, "a required flag is missing")
	assert.Zero(t, f.Calls)
}

// set changes the hash and keeps everything else, the network among it, and drops what the service refuses back.
func TestRuntimeSetMergesTheHashIntoWhatIsThere(t *testing.T) {
	f := &runtimetest.Fake{}
	f.SeedVPC([]string{"s1"}, []string{"g1"}, map[string]string{"A": "b"}, "r")
	out, errOut, code := runRuntime(t, f, "set", "rid", "--hash", testHash)
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, "the runtime holds the hash\n", out)
	require.Len(t, f.Updated, 1)
	env, subnets, groups, requireS3, role := f.Update()
	assert.Equal(t, map[string]string{"A": "b", "WORKSPACE_TOKEN_HASH": testHash}, env)
	assert.Equal(t, []string{"s1"}, subnets)
	assert.Equal(t, []string{"g1"}, groups)
	assert.Nil(t, requireS3, "requireServiceS3Endpoint is not sent back")
	assert.Equal(t, "r", role)

	out, errOut, code = runRuntime(t, f, "set", "rid", "--hash", testHash, "--json")
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, `"hash_set": true`)
}

func TestRuntimeSetNeedsAHashInTheRightShape(t *testing.T) {
	f := &runtimetest.Fake{}
	_, _, code := runRuntime(t, f, "set", "rid")
	assert.NotZero(t, code, "--hash is required")
	_, errOut, code := runRuntime(t, f, "set", "rid", "--hash", "ABC")
	assert.Equal(t, 2, code, errOut)
	assert.Zero(t, f.Calls)
}

func TestRuntimeGetAndList(t *testing.T) {
	f := &runtimetest.Fake{}
	f.SeedNamed("loa_ws")
	out, errOut, code := runRuntime(t, f, "get", "rid")
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "status:   READY")
	assert.Contains(t, out, "ports:    [8000]")
	assert.Contains(t, out, "hash set: false")

	out, errOut, code = runRuntime(t, f, "get", "rid", "--json")
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, `"allowed_ports": [`)

	out, errOut, code = runRuntime(t, f, "list")
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "loa_ws")
	assert.Contains(t, out, "more: --after page2")

	out, errOut, code = runRuntime(t, f, "list", "--json", "--limit", "5")
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, `"next": "page2"`)
}

func TestRuntimeRmDeletesWithYesAndRefusesWithout(t *testing.T) {
	f := &runtimetest.Fake{}
	_, errOut, code := runRuntime(t, f, "rm", "rid")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "pass --yes")
	assert.Zero(t, f.Calls)

	out, errOut, code := runRuntime(t, f, "rm", "rid", "--yes")
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, "deleted\n", out)
	assert.Equal(t, []string{"rid"}, f.Deleted)

	f = &runtimetest.Fake{}
	out, errOut, code = runRuntime(t, f, "rm", "rid", "--yes", "--json")
	require.Equal(t, 0, code, errOut)
	assert.JSONEq(t, `{"deleted":"rid"}`, strings.TrimSpace(out))
}

func TestRuntimeCommandsAreOperatorsAndOutOfTheAgentRecipe(t *testing.T) {
	for _, a := range append(agentAllow(), agentAsk()...) {
		assert.NotContains(t, a, "admin runtime", "an operator's command stays out of the permission recipe")
	}
}

func TestRuntimeTakesTheProfileAndRegionFlags(t *testing.T) {
	f := &runtimetest.Fake{}
	_, errOut, code := runRuntime(t, f, "get", "rid", "--profile", "work", "--region", "us-west-2")
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, errOut, "profile=work region=us-west-2")
}
