package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestANamespaceIsAppPartitionAndKind(t *testing.T) {
	n, err := domain.NewNamespace("care", "blue", "notes")
	require.NoError(t, err)
	assert.Equal(t, domain.Namespace("care/blue/notes"), n)
	assert.True(t, n.Valid())

	app, err := domain.NewNamespace("care", "", "notes")
	require.NoError(t, err, "a kind held app-wide has no partition")
	assert.Equal(t, domain.Namespace("care//notes"), app)
	assert.True(t, app.Valid())
	assert.NotEqual(t, app, n)
}

func TestANamespaceRefusesWhatCouldNameAnother(t *testing.T) {
	for name, parts := range map[string][3]string{
		"no app":              {"", "blue", "notes"},
		"no kind":             {"care", "blue", ""},
		"a slash in the app":  {"care/x", "blue", "notes"},
		"a slash in the part": {"care", "bl/ue", "notes"},
		"a slash in the kind": {"care", "blue", "no/tes"},
		"a space":             {"care", "blue", "no tes"},
		"a control":           {"care", "blue\n", "notes"},
		"a NUL":               {"care", "blue", "no\x00tes"},
	} {
		_, err := domain.NewNamespace(parts[0], parts[1], parts[2])
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%s: %v", name, err)
	}
	for _, bad := range []domain.Namespace{"", "care", "care/notes", "care/blue/notes/more", "/blue/notes", "care/blue/", "a b/c/d"} {
		assert.False(t, bad.Valid(), "%q", bad)
	}
	// two namespaces that differ by where a part ends are two namespaces
	a, _ := domain.NewNamespace("a", "bc", "d")
	b, _ := domain.NewNamespace("ab", "c", "d")
	assert.NotEqual(t, a, b)
}

func TestAFilterMatchesWhenEveryKeyHoldsOneOfItsValues(t *testing.T) {
	meta := map[string]string{"scope": "x", "owner": "ann"}
	for name, c := range map[string]struct {
		f    domain.Filter
		want bool
	}{
		"nil":                 {nil, true},
		"empty":               {domain.Filter{}, true},
		"one key":             {domain.Filter{"scope": {"x"}}, true},
		"an alternative":      {domain.Filter{"scope": {"y", "x"}}, true},
		"two keys":            {domain.Filter{"scope": {"x"}, "owner": {"ann"}}, true},
		"one key misses":      {domain.Filter{"scope": {"x"}, "owner": {"bob"}}, false},
		"a value nobody has":  {domain.Filter{"scope": {"y"}}, false},
		"a key nobody has":    {domain.Filter{"session": {"s"}}, false},
		"a key with no value": {domain.Filter{"scope": {}}, false},
	} {
		assert.Equal(t, c.want, c.f.Matches(meta), name)
	}
	assert.True(t, domain.Filter(nil).Matches(nil))
	assert.False(t, domain.Filter{"scope": {"x"}}.Matches(nil), "a document with no meta passes no narrowing filter")
	assert.False(t, domain.Filter{"scope": {""}}.Matches(nil), "an absent key is not the empty value")
	assert.True(t, domain.Filter{"scope": {""}}.Matches(map[string]string{"scope": ""}))
}

func TestTheBuiltInEncryptionsAreTheThreeOfTheBrief(t *testing.T) {
	assert.Equal(t, []string{"node", "backend", "bring-your-own"}, []string{domain.EncryptionNode, domain.EncryptionBackend, domain.EncryptionBringYourOwn})
	assert.Equal(t, []domain.Mode{"lexical", "vector", "hybrid"}, []domain.Mode{domain.ModeLexical, domain.ModeVector, domain.ModeHybrid})
}
