package arbor

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The node's own service name is the config's, else the standard
// OTEL_SERVICE_NAME read through the node's environment seam, else "arbor".
func TestTheNodesServiceNameHonorsOTelServiceName(t *testing.T) {
	env := func(m map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
	}
	assert.Equal(t, "arbor", nodeServiceName("", env(nil)))
	assert.Equal(t, "arbor", nodeServiceName("", env(map[string]string{"OTEL_SERVICE_NAME": ""})))
	assert.Equal(t, "edge-node", nodeServiceName("", env(map[string]string{"OTEL_SERVICE_NAME": "edge-node"})))
	assert.Equal(t, "given", nodeServiceName("given", env(map[string]string{"OTEL_SERVICE_NAME": "edge-node"})))
}
