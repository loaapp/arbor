package cli

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Help never prints a value taken from the environment for a flag that may
// carry a credential (issue #57): cobra prints a flag's default, so such a
// flag keeps its built-in default, names its variable in its usage and reads
// the variable when the command runs (envflags.go).

var envVarInUsage = regexp.MustCompile(`ARBOR_[A-Z0-9_]+|OTEL_SERVICE_NAME`)

// plainEnvFlags are the flags whose environment default is no credential
// (a port, a model name, a path, a list of origins, a switch): they may keep
// showing it. Every other flag that takes its default from the environment
// fails the walk below until it joins credentialEnvFlags or this list.
var plainEnvFlags = map[string]string{
	"service-name": "a service name", "data-dir": "a directory", "auth": "an authenticator list",
	"ca": "a certificate path", "listen": "a listen address", "node-id": "an id",
	"artifact-dir": "a directory", "artifacts": "an s3:// location, its credentials from the AWS environment",
	"ui-dev": "a dev server address", "cors-origins": "origins", "app": "app directories",
	"public-url": "the node's own public address", "trace-url-template": "a link template",
	"env-name": "a name", "node-events": "a mode", "trace-store": "a mode", "tunables": "a mode",
	"behavior": "a mode", "model": "a model name", "model-api": "an API name",
	"tools": "a file path", "http-allow": "CIDRs and host:port pairs", "env-refs": "variable names",
	"credential-sources": "a file path", "credential-exec-dir": "a directory", "coding-home": "a directory",
	"coding-roots": "directories", "coding-sandbox": "strategy names", "coding-browser": "a command",
	"coding-docker-image": "an image name", "coding-docker-seccomp": "a file path",
	"coding-docker-scope": "a label", "coding-agentcore-region": "a region",
	"coding-agentcore-scope": "a label", "exchanges": "a mode", "exchanges-otel": "a mode", "sdk": "a path",
	"operator-audiences": "audiences", "identity-issuer": "a file path", "sign-in-url": "a page address",
	"identity-client": "a principal", "audience-scopes": "scope rows", "tls-cert": "a file path",
	"tls-key": "a file path", "tls": "a mode", "tls-san": "names",
	"content-encryption": "a mode", "pii-detector": "a mode", "allow-clear-content": "a switch", "content-key-ttl": "a duration",
	"content-search-index-ttl": "a duration",
	"auth-cookie":              "cookie name=scheme pairs, no value",
}

// credentialEnvFlags are the flags that may carry a credential and take the
// environment's value only when the command runs.
var credentialEnvFlags = map[string]string{
	"token": "ARBOR_TOKEN", "secret": "ARBOR_SECRET", "postgres": "ARBOR_POSTGRES_URL",
	"redis": "ARBOR_REDIS_ADDR", "otlp": "ARBOR_OTLP_ENDPOINT", "store": "ARBOR_STORE",
	"ephemeral": "ARBOR_EPHEMERAL", "server": "ARBOR_SERVER", "trace-redis": "ARBOR_TRACE_REDIS",
	"model-api-key": "ARBOR_MODEL_API_KEY", "model-base-url": "ARBOR_MODEL_BASE_URL",
	"model-header": "ARBOR_MODEL_HEADERS", "master-key-ref": "ARBOR_MASTER_KEY_REF",
}

func allCommands(c *cobra.Command) []*cobra.Command {
	out := []*cobra.Command{c}
	for _, s := range c.Commands() {
		out = append(out, allCommands(s)...)
	}
	return out
}

func markerOf(env string) string { return "MARKER-" + strings.ToLower(env) + "-5f3a9c" }

// setMarkers sets every variable the tree names in a flag's usage to a
// distinct marker, and returns them by variable.
func setMarkers(t *testing.T) map[string]string {
	t.Helper()
	vars := map[string]bool{}
	for _, c := range allCommands(NewRoot()) {
		c.Flags().VisitAll(func(f *pflag.Flag) {
			for _, v := range envVarInUsage.FindAllString(f.Usage, -1) {
				vars[v] = true
			}
		})
	}
	for _, v := range credentialEnvFlags {
		vars[v] = true
	}
	markers := map[string]string{}
	for v := range vars {
		if v == "ARBOR_ENV_FILE" || v == "ARBOR_DEV_PORT" {
			continue
		}
		markers[v] = markerOf(v)
		t.Setenv(v, markers[v])
	}
	return markers
}

func TestHelpNeverPrintsACredentialFromTheEnvironment(t *testing.T) {
	markers := setMarkers(t)
	root := NewRoot()
	seen := map[string]bool{}
	for _, c := range allCommands(root) {
		var buf bytes.Buffer
		c.SetOut(&buf)
		c.SetErr(&buf)
		require.NoError(t, c.Help())
		for env, m := range markers {
			if !plainVar(env) {
				assert.NotContains(t, buf.String(), m, "%s --help prints $%s", c.CommandPath(), env)
			}
		}
		// every flag with an environment default is a listed one
		c.Flags().VisitAll(func(f *pflag.Flag) {
			if !strings.Contains(f.DefValue, "MARKER-") {
				return
			}
			seen[f.Name] = true
			_, plain := plainEnvFlags[f.Name]
			assert.True(t, plain, "%s --%s takes its default from the environment: if it may carry a credential, use credentialString; else list it in plainEnvFlags", c.CommandPath(), f.Name)
		})
	}
	// the credential flags exist, name their variable and show no marker
	found := map[string]bool{}
	for _, c := range allCommands(root) {
		c.Flags().VisitAll(func(f *pflag.Flag) {
			env, ok := credentialEnvFlags[f.Name]
			if !ok {
				return
			}
			found[f.Name] = true
			assert.Contains(t, f.Usage, env, "%s --%s names its variable", c.CommandPath(), f.Name)
			assert.NotContains(t, f.DefValue, "MARKER-", "%s --%s", c.CommandPath(), f.Name)
		})
	}
	for name := range credentialEnvFlags {
		assert.True(t, found[name], "--%s is registered", name)
	}
}

// plainVar is true for a variable no credential flag reads.
func plainVar(env string) bool {
	for _, v := range credentialEnvFlags {
		if v == env {
			return false
		}
	}
	return true
}

func probeOf(cfg *cliConfig, args ...string) error {
	root := rootOf(cfg)
	probe := &cobra.Command{Use: "probe", RunE: func(*cobra.Command, []string) error { return nil }}
	addModelFlags(probe, cfg)
	root.AddCommand(probe)
	root.SetArgs(append([]string{"probe"}, args...))
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	return root.Execute()
}

func TestCredentialFlagsReadTheirVariableWhenTheCommandRuns(t *testing.T) {
	t.Setenv("ARBOR_TOKEN", "tok-env")
	t.Setenv("ARBOR_SECRET", "sec-env")
	t.Setenv("ARBOR_POSTGRES_URL", "postgres://u:pw@db/arbor")
	t.Setenv("ARBOR_MODEL_API_KEY", "key-env")
	t.Setenv("ARBOR_MODEL_HEADERS", "a=1,b=2")

	cfg := &cliConfig{}
	require.NoError(t, probeOf(cfg))
	assert.Equal(t, "tok-env", cfg.Token)
	assert.Equal(t, "sec-env", cfg.Secret)
	assert.Equal(t, "postgres://u:pw@db/arbor", cfg.PostgresURL)
	assert.Equal(t, "key-env", cfg.ModelAPIKey)
	assert.Equal(t, []string{"a=1", "b=2"}, cfg.modelHeaderPairs)

	// the flag wins over the variable
	cfg = &cliConfig{}
	require.NoError(t, probeOf(cfg, "--token", "tok-flag", "--model-header", "c=3"))
	assert.Equal(t, "tok-flag", cfg.Token)
	assert.Equal(t, []string{"c=3"}, cfg.modelHeaderPairs)
	assert.Equal(t, "sec-env", cfg.Secret)
}

func TestCredentialFlagsFallBackToTheirBuiltInDefault(t *testing.T) {
	for _, v := range credentialEnvFlags {
		t.Setenv(v, "")
	}
	cfg := &cliConfig{}
	require.NoError(t, probeOf(cfg))
	assert.Equal(t, "", cfg.Token)
	assert.Equal(t, "dev-secret-change-me", cfg.Secret)
	assert.Equal(t, "postgres://localhost/arbor?sslmode=disable", cfg.PostgresURL)
	assert.Equal(t, "localhost:6379", cfg.RedisAddr)
	assert.Equal(t, "http://localhost:11434/v1", cfg.ModelBaseURL)
	assert.Empty(t, cfg.modelHeaderPairs)
}

func TestAnErrorNeverEchoesAPasswordInTheServerAddress(t *testing.T) {
	c := &client{server: "https://op:s3cret-pw@node.example.com"}
	assert.NotContains(t, c.shown(), "s3cret-pw")
	assert.Contains(t, c.shown(), "node.example.com")
	assert.NotContains(t, c.requestError(assert.AnError).Error(), "s3cret-pw")
}
