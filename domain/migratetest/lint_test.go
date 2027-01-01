package migratetest_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/migratetest"
)

func migration(kind domain.MigrationKind, nonTx bool, pg, lite string) domain.Migration {
	return domain.Migration{Store: "kernel", Version: 2, Name: "m", Kind: kind, NonTransactional: nonTx,
		SQL: map[string]string{domain.DriverPostgres: pg, domain.DriverSQLite: lite}}
}

func expand(sql string) domain.Migration { return migration(domain.MigrationExpand, false, sql, sql) }

func rules(fs []migratetest.Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Driver+":"+f.Rule)
	}
	return out
}

var cfg = migratetest.LintConfig{
	Large: map[string]bool{"ledger": true},
	Sealed: map[string]map[string]bool{
		"session": {"params": true, "outcome": true, "params_v2": true},
		"note":    {"body": true},
	},
}

// The deliberately wrong migrations of the brief: each is a thing an expand
// migration must not do, and each is found, on each driver's text.
func TestAnExpandMigrationThatBreaksARuleIsFound(t *testing.T) {
	cases := []struct{ name, sql, rule string }{
		{"DROP COLUMN", `ALTER TABLE session DROP COLUMN note;`, migratetest.RuleDrop},
		{"DROP TABLE", `DROP TABLE IF EXISTS old_thing;`, migratetest.RuleDrop},
		{"DROP FUNCTION (a retained routine)", `DROP FUNCTION IF EXISTS commit_step(text, bigint);`, migratetest.RuleDrop},
		{"DROP INDEX", `DROP INDEX session_idx;`, migratetest.RuleDrop},
		{"RENAME COLUMN", `ALTER TABLE session RENAME COLUMN a TO b;`, migratetest.RuleRename},
		{"RENAME TABLE", `ALTER TABLE session RENAME TO sessions;`, migratetest.RuleRename},
		{"retype", `ALTER TABLE session ALTER COLUMN a TYPE bigint;`, migratetest.RuleRetype},
		{"retype, long form", `ALTER TABLE session ALTER COLUMN a SET DATA TYPE bigint;`, migratetest.RuleRetype},
		{"SET NOT NULL", `ALTER TABLE session ALTER COLUMN a SET NOT NULL;`, migratetest.RuleSetNotNull},
		{"a NOT NULL column with no default", `ALTER TABLE session ADD COLUMN a TEXT NOT NULL;`, migratetest.RuleNotNullColumn},
		{"a volatile default", `ALTER TABLE session ADD COLUMN a TEXT DEFAULT gen_random_uuid()::text;`, migratetest.RuleVolatileDefault},
		{"a CHECK that scans the table", `ALTER TABLE session ADD CONSTRAINT c CHECK (a > 0);`, migratetest.RuleConstraint},
		{"a foreign key that scans the table", `ALTER TABLE session ADD FOREIGN KEY (a) REFERENCES other (id);`, migratetest.RuleConstraint},
		{"an index forgotten CONCURRENTLY on a large table", `CREATE INDEX ledger_a ON ledger (a);`, migratetest.RuleIndexNotConcurrent},
		{"CONCURRENTLY inside the step's transaction", `CREATE INDEX CONCURRENTLY IF NOT EXISTS small_a ON small (a);`, migratetest.RuleConcurrentInTx},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := rules(migratetest.Lint(expand(c.sql), cfg))
			assert.Contains(t, got, domain.DriverPostgres+":"+c.rule)
		})
	}
}

func TestAnExpandMigrationThatFollowsTheRulesPasses(t *testing.T) {
	for name, sql := range map[string]string{
		"a nullable column":                `ALTER TABLE session ADD COLUMN a TEXT;`,
		"a column with a constant default": `ALTER TABLE session ADD COLUMN a TEXT NOT NULL DEFAULT 'x';`,
		"a number default":                 `ALTER TABLE session ADD COLUMN a INTEGER NOT NULL DEFAULT 0;`,
		"an index on a small table":        `CREATE INDEX small_a ON small (a);`,
		"a constraint not validated":       `ALTER TABLE session ADD CONSTRAINT c CHECK (a > 0) NOT VALID;`,
		"a new table":                      `CREATE TABLE fresh (id TEXT PRIMARY KEY, a TEXT NOT NULL);`,
		"words in a string and a comment":  "-- DROP TABLE x\nINSERT INTO t (a) VALUES ('ALTER TABLE x DROP COLUMN y');",
	} {
		t.Run(name, func(t *testing.T) {
			assert.Empty(t, migratetest.Lint(expand(sql), cfg))
		})
	}
	nonTx := migration(domain.MigrationExpand, true,
		`CREATE INDEX CONCURRENTLY IF NOT EXISTS ledger_a ON ledger (a);`, `CREATE INDEX IF NOT EXISTS ledger_a ON ledger (a);`)
	assert.Empty(t, migratetest.Lint(nonTx, cfg), "a large table's index, concurrently, in a step that says it cannot run in a transaction")
}

func TestOnlyAnExpandIsHeldToTheExpandRules(t *testing.T) {
	for _, kind := range []domain.MigrationKind{domain.MigrationContract, domain.MigrationData, domain.MigrationBaseline} {
		m := migration(kind, false, `ALTER TABLE session DROP COLUMN note; ALTER TABLE session ALTER COLUMN a SET NOT NULL;`, `ALTER TABLE session DROP COLUMN note;`)
		assert.Empty(t, migratetest.Lint(m, cfg), string(kind))
	}
	// the rules of the index builds are every kind's
	m := migration(domain.MigrationContract, false, `CREATE INDEX ledger_a ON ledger (a);`, `CREATE INDEX ledger_a ON ledger (a);`)
	assert.Contains(t, rules(migratetest.Lint(m, cfg)), "postgres:"+migratetest.RuleIndexNotConcurrent)
}

func TestANonTransactionalStepMustBeIdempotent(t *testing.T) {
	m := migration(domain.MigrationExpand, true, `CREATE INDEX CONCURRENTLY ledger_a ON ledger (a);`, `CREATE INDEX ledger_a ON ledger (a);`)
	assert.ElementsMatch(t, []string{"postgres:" + migratetest.RuleNonTxNotIdempotent, "sqlite:" + migratetest.RuleNonTxNotIdempotent}, rules(migratetest.Lint(m, cfg)))
}

func TestARuleIsAllowedByALineThatGivesItsReason(t *testing.T) {
	sql := "-- lint: allow drop: the column was never read, released in v1.4.0\nALTER TABLE session DROP COLUMN note;"
	assert.Empty(t, migratetest.Lint(expand(sql), cfg))

	// the allowance is for that rule alone
	both := "-- lint: allow drop: never read\nALTER TABLE session DROP COLUMN note; ALTER TABLE session RENAME COLUMN a TO b;"
	assert.Equal(t, []string{"postgres:rename", "sqlite:rename"}, rules(migratetest.Lint(expand(both), cfg)))

	// no reason, or no such rule: the line itself is the finding, and allows nothing
	for name, line := range map[string]string{
		"no reason":    "-- lint: allow drop",
		"empty reason": "-- lint: allow drop:   ",
		"unknown rule": "-- lint: allow dropping: because",
	} {
		t.Run(name, func(t *testing.T) {
			got := rules(migratetest.Lint(expand(line+"\nALTER TABLE session DROP COLUMN note;"), cfg))
			assert.Contains(t, got, "postgres:"+migratetest.RuleAllow)
			if name != "unknown rule" {
				assert.Contains(t, got, "postgres:"+migratetest.RuleDrop, "an allowance with no reason allows nothing")
			}
		})
	}
}

// A sealed column is opaque text to SQL (design §7): a step may add, drop
// and index around it and copy it whole into another sealed column, and may
// not read inside it, filter on it or write a value of its own making.
func TestAMigrationThatReadsASealedColumnIsFound(t *testing.T) {
	for name, sql := range map[string]string{
		"computes from it":       `UPDATE session SET status = upper(params);`,
		"filters on it":          `DELETE FROM session WHERE outcome = 'x';`,
		"writes a value of ours": `UPDATE session SET params = '{"a":1}';`,
		"selects it":             `INSERT INTO audit (v) SELECT params FROM session;`,
		"copies to a clear one":  `UPDATE session SET label = params;`,
		"copies and filters":     `UPDATE session SET params_v2 = params WHERE outcome IS NOT NULL;`,
		"retypes it, computing":  `ALTER TABLE session ALTER COLUMN params TYPE jsonb USING params::jsonb;`,
	} {
		t.Run(name, func(t *testing.T) {
			m := migration(domain.MigrationData, false, sql, sql)
			assert.Contains(t, rules(migratetest.Lint(m, cfg)), "postgres:"+migratetest.RuleSealedRead)
		})
	}
	for name, sql := range map[string]string{
		"a whole-value copy to a sealed column": `UPDATE session SET params_v2 = params;`,
		"an index around it":                    `CREATE INDEX session_p ON session (params);`,
		"a column beside it":                    `ALTER TABLE session ADD COLUMN params_v2 TEXT;`,
		"a drop of it":                          `ALTER TABLE session DROP COLUMN params;`,
		"another table's column of its name":    `UPDATE other SET params = 'x';`,
		"a clear column of the table":           `UPDATE session SET status = 'x' WHERE id = 'y';`,
	} {
		t.Run(name, func(t *testing.T) {
			m := migration(domain.MigrationData, false, sql, sql)
			assert.NotContains(t, rules(migratetest.Lint(m, cfg)), "postgres:"+migratetest.RuleSealedRead)
		})
	}
	allowed := "-- lint: allow sealed-read: the digest of the clear text, never the sealed one\nUPDATE session SET status = upper(params);"
	assert.Empty(t, migratetest.Lint(migration(domain.MigrationData, false, allowed, allowed), cfg))
}

func TestTheLargeTablesFileIsReadByLine(t *testing.T) {
	got, err := migratetest.ParseLargeTables("# the tables whose index builds block writers\nledger\n\n  ledger_blob  # a comment\n")
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"ledger": true, "ledger_blob": true}, got)
	_, err = migratetest.ParseLargeTables("two words\n")
	assert.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "line 1"), err.Error())
}
