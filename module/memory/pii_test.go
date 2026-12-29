package memory_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/piitest"
	mem "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/memory/store/memory"
)

// A note's key is a control field, stored in clear (docs/2026-12-26-design-content-encryption.md
// §14A): a key the detector flags is refused and nothing is written; the
// note's text is a body, sealed or not, and never the detector's.
func TestANoteKeyTheDetectorFlagsIsRefusedAndNothingIsWritten(t *testing.T) {
	ctx := context.Background()
	det := piitest.NewMemory()
	store := memory.New()
	m := mem.New(store, &clock{t0}).WithPIIDetector(det)
	d, err := m.Declare(json.RawMessage(`{"scopes": ["app/all"]}`))
	require.NoError(t, err)
	decl, err := mem.Check(d)
	require.NoError(t, err)
	v := mem.Viewer{App: "rpg", Operator: true, By: "ops"}

	_, err = m.Write(ctx, v, decl, "c1", mem.Op{Key: "ann@example.com", Scope: "app/all", Text: "likes tea"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePIIFound), "%v", err)
	assert.NotContains(t, err.Error(), "example.com")
	notes, err := m.List(ctx, v, decl, "app/all", "")
	require.NoError(t, err)
	assert.Empty(t, notes, "a refused write left no note")

	_, err = m.Write(ctx, v, decl, "c2", mem.Op{Key: "tea-preference", Scope: "app/all", Text: "mail ann@example.com about it"})
	require.NoError(t, err, "personal data in a body is not the detector's business")

	det.SetDown(true)
	_, err = m.Write(ctx, v, decl, "c3", mem.Op{Key: "coffee-preference", Scope: "app/all", Text: "none"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePIIDetectorUnavailable))
	assert.True(t, domain.IsRetryable(err))
	notes, err = m.List(ctx, v, decl, "app/all", "")
	require.NoError(t, err)
	assert.Len(t, notes, 1, "a note is not written because the detector was away")
	assert.Equal(t, []string{domain.PIIWhereNoteKey, domain.PIIWhereNoteKey, domain.PIIWhereNoteKey}, det.Wheres())
}

func TestAModuleWithNoDetectorAsksNoOne(t *testing.T) {
	m := mem.New(memory.New(), &clock{t0}).WithPIIDetector(nil)
	d, err := m.Declare(json.RawMessage(`{"scopes": ["app/all"]}`))
	require.NoError(t, err)
	decl, err := mem.Check(d)
	require.NoError(t, err)
	_, err = m.Write(context.Background(), mem.Viewer{App: "rpg", Operator: true, By: "ops"}, decl, "c1", mem.Op{Key: "ann@example.com", Scope: "app/all", Text: "x"})
	require.NoError(t, err, "the default flags nothing: the key stays as the author wrote it")
}
