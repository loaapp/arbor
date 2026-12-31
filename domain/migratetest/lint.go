package migratetest

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The migration linter (docs/2026-12-29-design-migrations.md §3, §4 proof 3
// and §7). A migration's statements are split (domain.SplitStatements, no
// parser dependency) and read as words (domain.StatementWords); squawk's and
// Atlas's lint are the prior art, and their rules for Postgres lock levels
// are the list.
//
// An expand migration (the kind that runs before the fleet rolls, while the
// previous binary still reads the database) may not drop, rename, retype,
// tighten (NOT NULL, a constraint that scans the table) or give a column a
// default that rewrites it. Every kind is held to the rules of an index
// build on a large table and of a step that cannot run in a transaction,
// and to §7's rule that no SQL reads inside a sealed value. A migration that
// must break a rule says so, in a line a reviewer reads:
//
//	-- lint: allow <rule>: <reason>
//
// anywhere in the migration's text for the driver it concerns (so a rule is
// allowed in the Postgres file and not in the SQLite one). The reason is
// required, the rule must be one below, and the line allows that rule alone.

// The linter's rules, as an allow line names them.
const (
	RuleDrop            = "drop"
	RuleRename          = "rename"
	RuleRetype          = "retype"
	RuleSetNotNull      = "not-null"
	RuleNotNullColumn   = "not-null-column"
	RuleVolatileDefault = "volatile-default"
	RuleConstraint      = "constraint"
	// RuleIndexNotConcurrent is an index built on a table of
	// schema/large-tables.txt without CONCURRENTLY (Postgres): it blocks
	// every writer for as long as the build takes.
	RuleIndexNotConcurrent = "index-not-concurrent"
	// RuleConcurrentInTx is CREATE or DROP INDEX CONCURRENTLY in a step that
	// does not say it is non-transactional: Postgres refuses it inside the
	// transaction the runner would wrap the step in.
	RuleConcurrentInTx = "concurrent-in-transaction"
	// RuleNonTxNotIdempotent is a statement of a non-transactional step that
	// the next migrate could not run again after a part of the step took
	// effect (the step is resumed, never undone).
	RuleNonTxNotIdempotent = "non-transactional-not-idempotent"
	// RuleSealedRead is a statement that reads inside, filters on or writes a
	// value of its own making to a sealed column (domain.SealedTable).
	RuleSealedRead = "sealed-read"
	// RuleAllow is an allow line that gives no reason or names no rule.
	RuleAllow = "allow"
)

var lintRules = []string{RuleDrop, RuleRename, RuleRetype, RuleSetNotNull, RuleNotNullColumn, RuleVolatileDefault,
	RuleConstraint, RuleIndexNotConcurrent, RuleConcurrentInTx, RuleNonTxNotIdempotent, RuleSealedRead}

// LintRules are the names an allow line may use.
func LintRules() []string { return append([]string(nil), lintRules...) }

// LintConfig is what the rules read besides the migration.
type LintConfig struct {
	// Large names the tables whose index builds must not block writers
	// (schema/large-tables.txt).
	Large map[string]bool
	// Sealed is each sealed table's sealed columns (domain.SealedTable).
	Sealed map[string]map[string]bool
}

// Finding is one rule a migration breaks.
type Finding struct {
	Store     string
	Version   int
	Name      string
	Driver    string
	Rule      string
	Statement string
	Reason    string
}

func (f Finding) String() string {
	return fmt.Sprintf("%s %d %s (%s): %s: %s [`-- lint: allow %s: <reason>` allows it]\n    %s", f.Store, f.Version, f.Name, f.Driver, f.Rule, f.Reason, f.Rule, f.Statement)
}

var allowLine = regexp.MustCompile(`^--\s*lint:\s*allow\s+([A-Za-z0-9_-]+)\s*(?::\s*(.*))?$`)

// Lint reports what a migration breaks, per driver, in a fixed order.
func Lint(m domain.Migration, c LintConfig) []Finding {
	var out []Finding
	drivers := make([]string, 0, len(m.SQL))
	for d := range m.SQL {
		if d == domain.DriverSQLite || d == domain.DriverPostgres {
			drivers = append(drivers, d)
		}
	}
	sort.Strings(drivers)
	for _, driver := range drivers {
		text := m.SQL[driver]
		add := func(rule, stmt, reason string) {
			out = append(out, Finding{Store: m.Store, Version: m.Version, Name: m.Name, Driver: driver, Rule: rule, Statement: squeezed(stmt), Reason: reason})
		}
		allowed := map[string]bool{}
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "--") || !strings.Contains(line, "lint:") {
				continue
			}
			g := allowLine.FindStringSubmatch(line)
			switch {
			case g == nil:
				add(RuleAllow, line, "an allow line reads `-- lint: allow <rule>: <reason>`")
			case !knownRule(g[1]):
				add(RuleAllow, line, fmt.Sprintf("there is no rule %q (the rules: %s)", g[1], strings.Join(lintRules, ", ")))
			case strings.TrimSpace(g[2]) == "":
				add(RuleAllow, line, "an allowance gives its reason; this one allows nothing")
			default:
				allowed[g[1]] = true
			}
		}
		if m.Kind == domain.MigrationBaseline {
			continue
		}
		for _, stmt := range domain.SplitStatements(text) {
			for _, f := range lintStatement(stmt, domain.StatementWords(stmt), m, driver, c) {
				if !allowed[f[0]] {
					add(f[0], stmt, f[1])
				}
			}
		}
	}
	return out
}

func knownRule(r string) bool {
	for _, k := range lintRules {
		if k == r {
			return true
		}
	}
	return false
}

func squeezed(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}

// lintStatement is the (rule, reason) pairs one statement breaks.
func lintStatement(stmt string, w []string, m domain.Migration, driver string, c LintConfig) [][2]string {
	if len(w) == 0 {
		return nil
	}
	var out [][2]string
	add := func(rule, reason string) { out = append(out, [2]string{rule, reason}) }
	expand := m.Kind == domain.MigrationExpand

	switch w[0] {
	case "drop":
		if expand {
			add(RuleDrop, "an expand migration drops nothing the previous release's binary may still read; a drop is a contract migration's")
		}
		if hasSeq(w, "index", "concurrently") && driver == domain.DriverPostgres && !m.NonTransactional {
			add(RuleConcurrentInTx, "DROP INDEX CONCURRENTLY cannot run in the step's transaction: the migration must say NonTransactional (`-- transactional: false`)")
		}
	case "create":
		if i := indexOf(w, "index"); i >= 0 && i <= 2 {
			concurrently := hasSeq(w, "index", "concurrently") || hasSeq(w, "unique", "index", "concurrently")
			table := ""
			if j := indexOf(w, "on"); j >= 0 {
				if k := skipTo(w, j+1, "only"); k < len(w) {
					table = unqualified(w[k])
				}
			}
			if concurrently && driver == domain.DriverPostgres && !m.NonTransactional {
				add(RuleConcurrentInTx, "CREATE INDEX CONCURRENTLY cannot run in the step's transaction: the migration must say NonTransactional (`-- transactional: false`)")
			}
			if !concurrently && driver == domain.DriverPostgres && c.Large[table] {
				add(RuleIndexNotConcurrent, fmt.Sprintf("%s is a large table (schema/large-tables.txt): build the index CONCURRENTLY, in a non-transactional step", table))
			}
		}
	case "alter":
		out = append(out, lintAlter(w, expand)...)
	}

	if m.NonTransactional && !hasSeq(w, "if", "exists") && !hasSeq(w, "if", "not", "exists") {
		switch {
		case w[0] == "create" && !hasSeq(w, "or", "replace"), w[0] == "drop",
			w[0] == "alter" && hasSeq(w, "add", "column"):
			add(RuleNonTxNotIdempotent, "a non-transactional step is run again from its start after a part of it took effect: IF [NOT] EXISTS on every statement")
		}
	}
	if sealedRead(w, c.Sealed) {
		add(RuleSealedRead, "no SQL step reads inside a sealed value (design §7): copy a sealed column whole into another sealed column, or write a Go data step")
	}
	return out
}

// lintAlter is an ALTER's clauses held to the expand rules.
func lintAlter(w []string, expand bool) [][2]string {
	var out [][2]string
	add := func(rule, reason string) { out = append(out, [2]string{rule, reason}) }
	if len(w) < 3 {
		return nil
	}
	if w[1] != "table" {
		if expand && indexOf(w, "rename") >= 0 {
			add(RuleRename, "an expand migration renames nothing the previous release's binary may still use")
		}
		return out
	}
	if !expand {
		return nil
	}
	i := skipTo(w, 2, "if", "exists", "only")
	if i+1 >= len(w) {
		return nil
	}
	for _, cl := range clauses(w[i+1:]) {
		switch cl[0] {
		case "drop":
			add(RuleDrop, "an expand migration drops nothing the previous release's binary may still read; a drop is a contract migration's")
		case "rename":
			add(RuleRename, "an expand migration renames nothing the previous release's binary may still use")
		case "alter":
			j := 1
			if wordAt(cl, j) == "column" {
				j++
			}
			j++ // the column's name
			switch {
			case wordAt(cl, j) == "type", wordAt(cl, j) == "set" && wordAt(cl, j+1) == "data" && wordAt(cl, j+2) == "type":
				add(RuleRetype, "an expand migration changes no column's type: the previous release's binary writes the old one")
			case wordAt(cl, j) == "set" && wordAt(cl, j+1) == "not" && wordAt(cl, j+2) == "null":
				add(RuleSetNotNull, "SET NOT NULL scans the table under a lock and fails the previous release's inserts; tighten in a contract migration")
			}
		case "add":
			j := 1
			if wordAt(cl, j) == "column" {
				j++
			}
			switch wordAt(cl, j) {
			case "constraint", "check", "foreign", "primary", "unique", "exclude":
				if !hasSeq(cl, "not", "valid") && !hasSeq(cl, "using", "index") {
					add(RuleConstraint, "a constraint added valid scans the table under a lock: ADD it NOT VALID, then VALIDATE CONSTRAINT in a later step (or USING INDEX)")
				}
			default:
				if hasSeq(cl, "not", "null") && !contains(cl, "default") && !contains(cl, "generated") {
					add(RuleNotNullColumn, "a NOT NULL column with no default fails every insert of the previous release's binary and a rewrite of the table; add it nullable, or with a constant default")
				}
				if k := indexOf(cl, "default"); k >= 0 {
					for _, x := range cl[k+1:] {
						if volatileFuncs[x] {
							add(RuleVolatileDefault, fmt.Sprintf("a default that calls %s() rewrites the table under a lock; add the column nullable and backfill", x))
							break
						}
					}
				}
			}
		}
	}
	return out
}

var volatileFuncs = map[string]bool{"random": true, "gen_random_uuid": true, "uuid_generate_v4": true, "clock_timestamp": true,
	"timeofday": true, "nextval": true, "txid_current": true, "setseed": true, "statement_timestamp": true}

// clauses splits an ALTER TABLE's actions at its top-level commas.
func clauses(w []string) [][]string {
	var out [][]string
	depth, start := 0, 0
	for i, x := range w {
		switch x {
		case "(":
			depth++
		case ")":
			depth--
		case ",":
			if depth == 0 {
				out = append(out, w[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, w[start:])
	var nonEmpty [][]string
	for _, c := range out {
		if len(c) > 0 {
			nonEmpty = append(nonEmpty, c)
		}
	}
	return nonEmpty
}

// sealedRead says whether a statement reads inside a sealed column, filters
// on it or writes it a value of its own making. DDL around a column (add,
// drop, index) is not a read; a CREATE TABLE … AS SELECT and a retype with
// USING compute and are; the one DML that is not a read is the whole-value
// copy `UPDATE t SET a = b` between two sealed columns of one table (that
// they are of one class is the reviewer's, and the same change's
// SealedTable's).
func sealedRead(w []string, sealed map[string]map[string]bool) bool {
	switch w[0] {
	case "insert", "update", "delete", "select", "with", "merge", "replace":
	case "create":
		if !contains(w, "select") {
			return false
		}
	case "alter":
		if !contains(w, "using") {
			return false
		}
	default:
		return false
	}
	var tables []string
	for t := range sealed {
		if contains(w, t) || contains(w, "public."+t) {
			tables = append(tables, t)
		}
	}
	if len(tables) == 0 {
		return false
	}
	named := func(ws []string) bool {
		for _, t := range tables {
			for _, x := range ws {
				if sealed[t][unqualified(x)] {
					return true
				}
			}
		}
		return false
	}
	if !named(w) {
		return false
	}
	if len(tables) == 1 && w[0] == "update" && len(w) >= 6 && unqualified(w[1]) == tables[0] && w[2] == "set" && w[4] == "=" {
		t := sealed[tables[0]]
		tail := w[6:]
		if t[w[3]] && t[w[5]] && w[3] != w[5] && (len(tail) == 0 || tail[0] == "where" && !named(tail)) {
			return false
		}
	}
	return true
}

func unqualified(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i+1:]
	}
	return name
}

func indexOf(w []string, x string) int {
	for i, y := range w {
		if y == x {
			return i
		}
	}
	return -1
}

func contains(w []string, x string) bool { return indexOf(w, x) >= 0 }

func wordAt(w []string, i int) string {
	if i < len(w) {
		return w[i]
	}
	return ""
}

func hasSeq(w []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(w); i++ {
		ok := true
		for j, s := range seq {
			if w[i+j] != s {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func skipTo(w []string, i int, skip ...string) int {
	for i < len(w) && contains(skip, w[i]) {
		i++
	}
	return i
}

// ParseLargeTables reads schema/large-tables.txt: one table a line, blank
// lines and #-comments ignored.
func ParseLargeTables(text string) (map[string]bool, error) {
	out := map[string]bool{}
	for n, line := range strings.Split(text, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.ContainsAny(line, " \t") {
			return nil, fmt.Errorf("large-tables.txt line %d: one table a line, not %q", n+1, line)
		}
		out[line] = true
	}
	return out, nil
}
