package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

func TestStatementWordsReadsOnlyWhatIsSQL(t *testing.T) {
	got := domain.StatementWords(`ALTER TABLE "Synth_Item" -- DROP TABLE x
  ADD COLUMN note TEXT DEFAULT 'it''s; DROP' /* DROP COLUMN */`)
	assert.Equal(t, []string{"alter", "table", "synth_item", "add", "column", "note", "text", "default", "'"}, got,
		"comments are gone, a quoted identifier is its name, a string literal is one token")
}

func TestTouchedTablesAreThoseWhoseStatisticsAStepOutdates(t *testing.T) {
	cases := []struct {
		name, sql string
		want      []string
	}{
		{"a column", `ALTER TABLE a ADD COLUMN x TEXT;`, []string{"a"}},
		{"a column of a qualified table, if exists", `ALTER TABLE IF EXISTS ONLY public.a ADD x TEXT`, []string{"public.a"}},
		{"an index", `CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS i ON b (x)`, []string{"b"}},
		{"both, once each, in order", `CREATE INDEX i ON b (x); ALTER TABLE a ADD COLUMN y INT; CREATE INDEX j ON b (y);`, []string{"b", "a"}},
		{"a constraint adds no column", `ALTER TABLE a ADD CONSTRAINT c CHECK (x > 0)`, nil},
		{"a drop", `ALTER TABLE a DROP COLUMN x; DROP INDEX i`, nil},
		{"a table made new", `CREATE TABLE c (id TEXT)`, nil},
		{"a string that says so", `INSERT INTO a (x) VALUES ('ALTER TABLE z ADD COLUMN q')`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, domain.TouchedTables(c.sql))
		})
	}
}
