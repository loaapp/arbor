package cli

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --trace-redis is the fleet trace store's own instance: empty by default
// (it shares the --ephemeral one), ARBOR_TRACE_REDIS read when the command runs, a flag over
// it, and the retention's help names the 6h default.
func TestTraceRedisFlag(t *testing.T) {
	parse := func(args ...string) (*cliConfig, *cobra.Command) {
		cfg := &cliConfig{}
		c := &cobra.Command{Use: "x"}
		addNodeEventFlags(c, cfg)
		require.NoError(t, c.Flags().Parse(args))
		require.NoError(t, applyCredentialEnv(c, nil))
		return cfg, c
	}
	t.Setenv("ARBOR_TRACE_REDIS", "")
	cfg, c := parse()
	assert.Empty(t, cfg.TraceRedis, "no instance of its own by default")
	assert.Contains(t, c.Flags().Lookup("trace-redis").Usage, "allkeys-lru")
	assert.Contains(t, c.Flags().Lookup("trace-retention").Usage, "0 = 6h")

	t.Setenv("ARBOR_TRACE_REDIS", "traces.internal:6379")
	cfg, _ = parse()
	assert.Equal(t, "traces.internal:6379", cfg.TraceRedis, "the environment, read when the command runs")

	cfg, _ = parse("--trace-redis", "other:6380")
	assert.Equal(t, "other:6380", cfg.TraceRedis, "the flag over it")
}
