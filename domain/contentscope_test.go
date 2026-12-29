package domain_test

import (
	"testing"

	"github.com/loaapp/arbor/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContentOwnerIsTheScopeContentScopeNames(t *testing.T) {
	for _, s := range []domain.Session{
		{ID: "s1", Definition: domain.Definition{App: "a"}},
		{ID: "s2", Definition: domain.Definition{App: "a", Partition: "p"}},
		{ID: "s3", Definition: domain.Definition{App: "a", Partition: ""}, OriginApp: "b"},
		{ID: "s4", Definition: domain.Definition{App: "a"}, OriginApp: "b", OriginPartition: "q"},
		{ID: "s5", Definition: domain.Definition{App: "a", Partition: "p"}, OriginApp: "b", OriginPartition: "q"},
	} {
		assert.Equal(t, domain.ContentScope(s), domain.ContentOwnerOf(s).Scope(), s.ID)
	}
}

func TestCheckContentScope(t *testing.T) {
	row := domain.Session{ID: "s1", Definition: domain.Definition{App: "a", Partition: "p"}}
	own := domain.ContentOwnerOf(row)
	require.NoError(t, domain.CheckContentScope(row, "", domain.ContentOwner{}), "a write that states nothing has nothing to refuse")
	require.NoError(t, domain.CheckContentScope(row, "s1", own))
	for name, c := range map[string]struct {
		session string
		owner   domain.ContentOwner
	}{
		"another session":   {"s2", own},
		"another app":       {"s1", domain.ContentOwner{App: "b", Partition: "p"}},
		"another partition": {"s1", domain.ContentOwner{App: "a", Partition: "q"}},
		"no partition":      {"s1", domain.ContentOwner{App: "a"}},
	} {
		err := domain.CheckContentScope(row, c.session, c.owner)
		require.Error(t, err, name)
		assert.Equal(t, domain.CodeContentScopeMismatch, domain.CodeOf(err), name)
		assert.False(t, domain.IsRetryable(err), name)
	}
	imp := domain.Session{ID: "i", Definition: domain.Definition{App: "a"}, OriginApp: "b", OriginPartition: "q"}
	require.NoError(t, domain.CheckContentScope(imp, "i", domain.ContentOwner{App: "b", Partition: "q"}))
	require.Error(t, domain.CheckContentScope(imp, "i", domain.ContentOwner{App: "a"}), "an import's scope is its origin's")
}
