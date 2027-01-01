package arbor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

func TestANodesConnectionNameCarriesItsReleaseAndFitsPostgres(t *testing.T) {
	assert.Equal(t, "arbor/v1.2.0/node-a", nodeAppName("v1.2.0", "node-a"))
	long := nodeAppName("v1.2.0", strings.Repeat("n", 100))
	assert.Len(t, long, 63, "Postgres keeps 63 bytes of an application_name")
	assert.True(t, strings.HasPrefix(long, "arbor/v1.2.0/n"))
}

// The fleet's reflection is the first source: the release a node says it is.
func TestTheFleetListsEachNodeWithTheReleaseItReflects(t *testing.T) {
	ctx := context.Background()
	clock := memory.NewClock(time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC))
	eph := memory.NewEphemeralStore()
	put := func(id string, r domain.NodeReflection) {
		raw, err := json.Marshal(r)
		require.NoError(t, err)
		require.NoError(t, eph.HashSet(ctx, domain.FleetKey(), id, string(raw), time.Minute, clock.Now()))
	}
	put("node-new", domain.NodeReflection{Schema: &domain.NodeSchema{Release: "v1.1.0"}})
	put("node-old", domain.NodeReflection{})
	require.NoError(t, eph.HashSet(ctx, domain.FleetKey(), "node-junk", "not json", time.Minute, clock.Now()))

	got, err := fleetNodes(ctx, eph, clock)
	require.NoError(t, err)
	byID := map[string]domain.RegisteredNode{}
	for _, n := range got {
		byID[n.ID] = n
	}
	require.Len(t, byID, 3)
	assert.Equal(t, "v1.1.0", byID["node-new"].Release)
	assert.Equal(t, "", byID["node-old"].Release, "a node that reports no release: behind any floor")
	assert.Equal(t, "", byID["node-junk"].Release, "so is one whose reflection cannot be read")
	assert.Equal(t, "fleet", byID["node-new"].Source)
}
