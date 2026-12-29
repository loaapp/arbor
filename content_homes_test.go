package arbor_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/content/artifact"
	"github.com/loaapp/arbor/domain"
	artifactsmod "github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/quality"
)

// Every home a module names for its blobs has a placement in the sealing blob
// store (content/artifact.HomeScopes), by the function the module itself
// builds the home with: a module whose home changes shape, or a new one,
// fails here rather than at the first sealed write.
func TestEveryModuleHomeHasAPlacement(t *testing.T) {
	for _, app := range []string{"rpg", "support-bot", "Acme.Co_2"} {
		for name, c := range map[string]struct {
			home   string
			want   domain.ScopeKey
			sealed bool
		}{
			"artifacts, partition":  {artifactsmod.Home(app, artifactsmod.PartitionScope("vale")), domain.PartitionScope(app, "vale"), true},
			"artifacts, app":        {artifactsmod.Home(app, "app"), domain.AppScope(app), true},
			"quality, partition":    {quality.Home(app, "vale"), domain.PartitionScope(app, "vale"), true},
			"quality, no partition": {quality.Home(app, ""), domain.AppScope(app), true},
			"coding, partition":     {coding.Home(app, "vale"), domain.PartitionScope(app, "vale"), true},
			"coding, no partition":  {coding.Home(app, ""), domain.AppScope(app), true},
			"catalog packages":      {catalog.PackageHome(app), "", false},
		} {
			got, sealed, err := artifact.ModuleHomeScope(c.home)
			require.NoError(t, err, "%s %q", name, app)
			assert.Equal(t, c.sealed, sealed, "%s %q", name, app)
			assert.Equal(t, c.want, got, "%s %q", name, app)
		}
	}
	// an app no scope admits is refused, never sealed under a guessed key
	_, _, err := artifact.ModuleHomeScope(quality.Home("r/p", ""))
	assert.True(t, domain.HasCode(err, domain.CodeContentHome), "%v", err)
}
