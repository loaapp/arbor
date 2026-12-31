package domain

import (
	"context"
	"strings"
)

// What the runner and the migration linter (domain/migratetest) know of a
// migration's text without a SQL parser: its statements split
// (SplitStatements), each read as words (StatementWords). squawk's and
// Atlas's lint are the prior art; their rules are about the first words of a
// statement, and so are these.

// StatementWords reads one statement as lower-case words: an identifier or
// keyword is one word (a quoted identifier, unquoted, is its name), a string
// literal is the single word "'", a number is itself, and any other
// character is a word of its own. Comments are gone. It is a reading for
// recognising statements, never for running them.
func StatementWords(stmt string) []string {
	var out []string
	for i := 0; i < len(stmt); {
		c := stmt[i]
		switch {
		case c == '-' && strings.HasPrefix(stmt[i:], "--"):
			j := strings.IndexByte(stmt[i:], '\n')
			if j < 0 {
				return out
			}
			i += j
		case c == '/' && strings.HasPrefix(stmt[i:], "/*"):
			j := strings.Index(stmt[i+2:], "*/")
			if j < 0 {
				return out
			}
			i += 2 + j + 2
		case c == '\'':
			i = skipQuoted(stmt, i, '\'')
			out = append(out, "'")
		case c == '"':
			end := skipQuoted(stmt, i, '"')
			out = append(out, strings.ToLower(strings.ReplaceAll(stmt[i+1:max(i+1, end-1)], `""`, `"`)))
			i = end
		case c == '$' && dollarTag(stmt[i:]) != "":
			tag := dollarTag(stmt[i:])
			end := len(stmt)
			if j := strings.Index(stmt[i+len(tag):], tag); j >= 0 {
				end = i + len(tag) + j + len(tag)
			}
			out = append(out, "'")
			i = end
		case isWordByte(c):
			j := i
			for j < len(stmt) && isWordByte(stmt[j]) {
				j++
			}
			out = append(out, strings.ToLower(stmt[i:j]))
			i = j
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		default:
			out = append(out, string(c))
			i++
		}
	}
	return out
}

func isWordByte(c byte) bool {
	return c == '_' || c == '$' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// skipQuoted is the index after the quote that closes the one at i (a
// doubled quote is inside), or the end of s.
func skipQuoted(s string, i int, q byte) int {
	j := i + 1
	for j < len(s) {
		if s[j] == q {
			if j+1 < len(s) && s[j+1] == q {
				j += 2
				continue
			}
			return j + 1
		}
		j++
	}
	return len(s)
}

// TouchedTables are the tables a migration's statements leave without
// statistics worth the name: a table that gained a column or an index
// (ALTER TABLE … ADD [COLUMN], CREATE [UNIQUE] INDEX … ON), each once, in
// the order the text first names them. The runner analyzes them after the
// step: the plan survey's pins are about plans on analyzed tables, and a
// freshly migrated one has none.
func TouchedTables(sql string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(t string) {
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	for _, stmt := range SplitStatements(sql) {
		w := StatementWords(stmt)
		switch {
		case hasPrefixWords(w, "alter", "table"):
			i := skipWords(w, 2, "if", "exists", "only")
			if i >= len(w) {
				continue
			}
			table := w[i]
			if i+1 < len(w) && w[i+1] == "add" {
				switch next := wordAt(w, i+2); next {
				case "constraint", "primary", "unique", "check", "foreign", "exclude":
				default:
					add(table)
				}
			}
		case hasPrefixWords(w, "create", "index"), hasPrefixWords(w, "create", "unique", "index"):
			for i, x := range w {
				if x == "on" {
					j := skipWords(w, i+1, "only")
					if j < len(w) {
						add(w[j])
					}
					break
				}
			}
		}
	}
	return out
}

func hasPrefixWords(w []string, prefix ...string) bool {
	if len(w) < len(prefix) {
		return false
	}
	for i, p := range prefix {
		if w[i] != p {
			return false
		}
	}
	return true
}

func wordAt(w []string, i int) string {
	if i < len(w) {
		return w[i]
	}
	return ""
}

// skipWords is the index of the first word from i that is not one of skip.
func skipWords(w []string, i int, skip ...string) int {
	for i < len(w) {
		found := false
		for _, s := range skip {
			if w[i] == s {
				found = true
			}
		}
		if !found {
			break
		}
		i++
	}
	return i
}

// MigrationAnalyzer is the optional face of a MigrationBackend whose
// database keeps statistics (Postgres): the runner calls it after a step
// that gave a table a column or an index, with TouchedTables of the step's
// text. The in-memory backend records the call; SQLite's planner needs none.
type MigrationAnalyzer interface {
	Analyze(ctx context.Context, tables []string) error
}
