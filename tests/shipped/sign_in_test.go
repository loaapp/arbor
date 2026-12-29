package shipped_test

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The key a deployment's own sign-in page hands the bearer token over in is
// promised (docs/model.md, "Sign-in page"): localStorage `arbor.token`. The
// promise and the console's source are read together, so a rename of either
// breaks this test.
func TestTheSignInTokenKeyTheDocsPromiseIsTheOneTheConsoleReads(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(repoRoot, "web", "src", "infra", "token.ts"))
	require.NoError(t, err)
	m := regexp.MustCompile(`const TOKEN_KEY = '([^']+)';`).FindSubmatch(src)
	require.NotNil(t, m, "web/src/infra/token.ts names the operator's token key as TOKEN_KEY")
	key := string(m[1])
	assert.Equal(t, "arbor.token", key, "the key docs/model.md promises; changing it is a change to every deployment's sign-in page")
	assert.Regexp(t, `localStorage\.(get|set)Item\(TOKEN_KEY`, string(src), "the console reads and writes the key from localStorage")

	doc, err := os.ReadFile(filepath.Join(repoRoot, "docs", "model.md"))
	require.NoError(t, err)
	assert.Contains(t, string(doc), "`localStorage` under the key `"+key+"`", "docs/model.md promises the key the console reads")
	for _, name := range []string{"--sign-in-url", "arbor.WithSignInURL", "ARBOR_SIGN_IN_URL"} {
		assert.Contains(t, string(doc), name, "docs/model.md names %s", name)
	}
}
