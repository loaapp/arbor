package domain

import (
	"context"
	"regexp"
	"sort"
	"strings"
)

// TableRebuild is SQLite's way to change what ALTER TABLE cannot: a column's
// type, a constraint, a default, the order of columns (design §8). It makes
// the statements of the documented procedure (sqlite.org/lang_altertable):
// the new table under a temporary name, the rows copied, the old table
// dropped, the new one renamed, then everything the drop took with it made
// again. A migration's data step runs it (Migration.Data: rb.Step), beside a
// SQL text for Postgres that does the same with ALTER.
//
// The runner's SQLite backend does the rest of the procedure for every step:
// it turns foreign keys off before the step's transaction (the pragma is a
// no-op inside one) and, when they were on, checks them before it commits and
// puts them back after; a step that leaves a row with no parent fails and
// leaves nothing. The shape comparison (the CI proof of §4) is what tells a
// rebuild that lost a column or an index: the head DDL is the answer.
type TableRebuild struct {
	// Table is the table's name, which it keeps.
	Table string
	// Create is the new table's CREATE TABLE statement, naming Table: the
	// one statement (no semicolon) the head DDL holds.
	Create string
	// Columns are the new table's columns the rows are copied into, in
	// order: every column of the new table that is not left to its default.
	Columns []string
	// Copy says, per column, the expression over the old table's columns that
	// fills it; a column with none is copied from the old column of its name.
	Copy map[string]string
	// After are the statements that make again what dropping the table
	// dropped with it: its indexes and triggers. A view over the table
	// survives the drop and needs none.
	After []string
}

var (
	identRE   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	createRE  = regexp.MustCompile(`(?is)^\s*CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:"([^"]+)"|` + "`([^`]+)`" + `|\[([^\]]+)\]|([A-Za-z_][A-Za-z0-9_]*))`)
	quotedRE  = regexp.MustCompile(`"`)
	rebuildSf = "__rebuild"
)

// Statements are the rebuild's statements in the order they run.
func (r TableRebuild) Statements() ([]string, error) {
	bad := func(field, why string) error {
		return Invalid("table rebuild: "+why, FieldDetail(field, "rebuild", why))
	}
	if !identRE.MatchString(r.Table) {
		return nil, bad("table", "the table's name is not a plain identifier: "+r.Table)
	}
	if len(r.Columns) == 0 {
		return nil, bad("columns", "no columns to copy")
	}
	have := map[string]bool{}
	for _, c := range r.Columns {
		if !identRE.MatchString(c) {
			return nil, bad("columns", "a column's name is not a plain identifier: "+c)
		}
		have[c] = true
	}
	var extra []string
	for c := range r.Copy {
		if !have[c] {
			extra = append(extra, c)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		return nil, bad("copy", "a copy names columns the rebuild does not copy into: "+strings.Join(extra, ", "))
	}
	if strings.Contains(r.Create, ";") {
		return nil, bad("create", "Create is one statement, with no semicolon")
	}
	m := createRE.FindStringSubmatchIndex(r.Create)
	if m == nil {
		return nil, bad("create", "Create is not a CREATE TABLE statement")
	}
	var name string
	for i := 2; i < len(m); i += 2 {
		if m[i] >= 0 {
			name = r.Create[m[i]:m[i+1]]
		}
	}
	if name != r.Table {
		return nil, bad("create", "Create makes table "+name+", not "+r.Table)
	}
	tmp := r.Table + rebuildSf
	create := `CREATE TABLE ` + quote(tmp) + r.Create[m[1]:]

	into := make([]string, len(r.Columns))
	from := make([]string, len(r.Columns))
	for i, c := range r.Columns {
		into[i] = quote(c)
		if expr, ok := r.Copy[c]; ok {
			from[i] = expr
		} else {
			from[i] = quote(c)
		}
	}
	out := []string{
		`DROP TABLE IF EXISTS ` + quote(tmp),
		create,
		`INSERT INTO ` + quote(tmp) + ` (` + strings.Join(into, ", ") + `) SELECT ` + strings.Join(from, ", ") + ` FROM ` + quote(r.Table),
		`DROP TABLE ` + quote(r.Table),
		// a view over the table is left standing by the drop, and the rename
		// of a modern SQLite checks every view and trigger: the legacy mode
		// does not, which is what the documented procedure needs
		`PRAGMA legacy_alter_table = ON`,
		`ALTER TABLE ` + quote(tmp) + ` RENAME TO ` + quote(r.Table),
		`PRAGMA legacy_alter_table = OFF`,
	}
	return append(out, r.After...), nil
}

func quote(name string) string { return `"` + quotedRE.ReplaceAllString(name, `""`) + `"` }

// Step is the rebuild as a migration's Data step. It runs on SQLite and
// does nothing on any other driver, where the migration's own SQL for that
// driver makes the same change.
func (r TableRebuild) Step(ctx context.Context, tx MigrationTx) error {
	if tx.Driver() != DriverSQLite {
		return nil
	}
	stmts, err := r.Statements()
	if err != nil {
		return err
	}
	for _, s := range stmts {
		if err := tx.Exec(ctx, s); err != nil {
			return err
		}
	}
	return nil
}
