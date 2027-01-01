package postgres

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The kernel store knows its call list (design §6): every routine a
// statement of this package CALLs or SELECTs by name is one 002_procs.sql
// defines, so the signature check of a database ahead of the binary has a
// routine to look for. A name that is neither is a routine written in a
// statement and missing from the file, or a builtin: a builtin is named here,
// with the few words a reader needs.
var callSite = regexp.MustCompile(`(?i)\b(?:CALL|SELECT|FROM|JOIN)\s+(?:\*\s+FROM\s+)?([a-z_][a-z0-9_]*)\(`)

// statements are the raw string literals of a Go file: where its SQL is
var statements = regexp.MustCompile("(?s)`[^`]*`")

var builtinCalls = map[string]bool{
	"count": true, "unnest": true, "generate_series": true, "coalesce": true, "max": true, "min": true,
	"nextval": true, "current_setting": true, "current_database": true, "jsonb_each_text": true,
	"jsonb_array_elements": true, "jsonb_agg": true, "jsonb_build_object": true, "array_agg": true,
	"string_agg": true, "split_part": true, "greatest": true, "floor": true, "func": true, "sum": true,
	"set_config": true, "bool_or": true, "clock_timestamp": true, "now": true, "lower": true, "upper": true, "length": true, "least": true,
}

func TestEveryRoutineTheStoreCallsIsInTheProceduresFile(t *testing.T) {
	defined := ExpectedRoutines()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	unknown := map[string][]string{}
	scanned := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		scanned++
		for _, lit := range statements.FindAllString(string(b), -1) {
			for _, m := range callSite.FindAllStringSubmatch(lit, -1) {
				name := strings.ToLower(m[1])
				if _, ok := defined[name]; ok || builtinCalls[name] || strings.HasPrefix(name, "pg_") {
					continue
				}
				unknown[name] = append(unknown[name], f)
			}
		}
	}
	require.Positive(t, scanned)
	var names []string
	for n := range unknown {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		t.Errorf("%s is called in %v and is not a routine of 002_procs.sql: name it there, or list it as a builtin here", n, unknown[n])
	}
	// the scan finds the calls it is meant to
	got := callSite.FindStringSubmatch("SELECT * FROM commit_step($1, $2)")
	require.Equal(t, "commit_step", got[1])
	got = callSite.FindStringSubmatch("CALL sweep($1)")
	require.Equal(t, "sweep", got[1])
}
