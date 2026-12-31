package migratetest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/migratetest"
)

func TestAShapeRoundTripsAndDiffsByName(t *testing.T) {
	a := migratetest.NewShape("sqlite")
	a.Tables["t"] = map[string]string{"id": "TEXT NOT NULL", "note": "TEXT"}
	a.Indexes["t_note"] = "t | CREATE INDEX t_note ON t (note)"
	back, err := migratetest.ParseShape(a.JSON())
	require.NoError(t, err)
	assert.Equal(t, a, back)
	assert.Empty(t, migratetest.DiffShapes(a, back))
	_, err = migratetest.ParseShape([]byte(`{"driver":"sqlite","extra":1}`))
	assert.Error(t, err)

	b := migratetest.NewShape("sqlite")
	b.Tables["t"] = map[string]string{"id": "TEXT", "other": "TEXT"}
	b.Tables["u"] = map[string]string{}
	got := migratetest.DiffShapes(a, b)
	assert.Equal(t, []string{
		"column t.id is TEXT, expected TEXT NOT NULL",
		"column t.note (TEXT) is missing",
		"column t.other (TEXT) is not expected",
		"table u is not expected",
		"index t_note is missing",
	}, got)
}
