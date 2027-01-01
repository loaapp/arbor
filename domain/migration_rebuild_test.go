package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestTableRebuildMakesTheTwelveSteps(t *testing.T) {
	r := domain.TableRebuild{
		Table:   "item",
		Create:  `CREATE TABLE item (id TEXT PRIMARY KEY, body TEXT NOT NULL DEFAULT '', n INTEGER NOT NULL)`,
		Copy:    map[string]string{"body": "coalesce(body, '')", "n": "0"},
		Columns: []string{"id", "body", "n"},
		After:   []string{`CREATE INDEX item_body_idx ON item (body)`},
	}
	stmts, err := r.Statements()
	require.NoError(t, err)
	require.Len(t, stmts, 8)
	assert.Equal(t, `DROP TABLE IF EXISTS "item__rebuild"`, stmts[0])
	assert.Equal(t, `CREATE TABLE "item__rebuild" (id TEXT PRIMARY KEY, body TEXT NOT NULL DEFAULT '', n INTEGER NOT NULL)`, stmts[1])
	assert.Equal(t, `INSERT INTO "item__rebuild" ("id", "body", "n") SELECT "id", coalesce(body, ''), 0 FROM "item"`, stmts[2])
	assert.Equal(t, `DROP TABLE "item"`, stmts[3])
	assert.Equal(t, `PRAGMA legacy_alter_table = ON`, stmts[4])
	assert.Equal(t, `ALTER TABLE "item__rebuild" RENAME TO "item"`, stmts[5])
	assert.Equal(t, `PRAGMA legacy_alter_table = OFF`, stmts[6])
	assert.Equal(t, `CREATE INDEX item_body_idx ON item (body)`, stmts[7])
}

func TestTableRebuildAcceptsTheCreateSpellingsSQLiteDoes(t *testing.T) {
	for _, create := range []string{
		`CREATE TABLE item (id TEXT)`,
		`create table item(id TEXT)`,
		`CREATE TABLE IF NOT EXISTS "item" (id TEXT)`,
		"CREATE TABLE `item` (id TEXT)",
	} {
		r := domain.TableRebuild{Table: "item", Create: create, Columns: []string{"id"}}
		stmts, err := r.Statements()
		require.NoError(t, err, create)
		assert.Contains(t, stmts[1], `"item__rebuild"`, create)
		assert.NotContains(t, stmts[1], "IF NOT EXISTS", "the temporary table is always new")
	}
}

func TestTableRebuildRefusesWhatItCannotMakeSafely(t *testing.T) {
	for name, r := range map[string]domain.TableRebuild{
		"no table":        {Create: `CREATE TABLE a (id TEXT)`, Columns: []string{"id"}},
		"no columns":      {Table: "a", Create: `CREATE TABLE a (id TEXT)`},
		"another table":   {Table: "a", Create: `CREATE TABLE b (id TEXT)`, Columns: []string{"id"}},
		"not a create":    {Table: "a", Create: `DROP TABLE a`, Columns: []string{"id"}},
		"a bad name":      {Table: `a"; DROP TABLE x; --`, Create: `CREATE TABLE a (id TEXT)`, Columns: []string{"id"}},
		"a bad column":    {Table: "a", Create: `CREATE TABLE a (id TEXT)`, Columns: []string{`id"`}},
		"a copy of none":  {Table: "a", Create: `CREATE TABLE a (id TEXT)`, Columns: []string{"id"}, Copy: map[string]string{"zz": "1"}},
		"a second create": {Table: "a", Create: `CREATE TABLE a (id TEXT); DROP TABLE a`, Columns: []string{"id"}},
	} {
		_, err := r.Statements()
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "req.invalid") || domain.HasCode(err, "internal"), "%s: %v", name, err)
	}
}
