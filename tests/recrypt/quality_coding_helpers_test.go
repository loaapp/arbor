package recryptmodules_test

import (
	"context"
	"database/sql"
	"github.com/loaapp/arbor/arbortest"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/recrypt/sqlplane"
	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/sqlite"
)

var mcSealedRe = regexp.MustCompile(`enc1\.[a-z]\.[A-Za-z0-9%._~-]+\.[A-Za-z0-9_-]+`)

// mcKernel is a kernel store on memory, whose database a module's store
// shares, with the sessions the module's rows name.
func mcKernel(t *testing.T) *sqlite.Store {
	t.Helper()
	k := arbortest.OpenSQLite(t, "")
	t.Cleanup(func() { _ = k.Close() })
	return k
}

func mcSession(t *testing.T, db *sql.DB, id, app, partition string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO session (id, app, status, partition) VALUES (?, ?, 'open', ?)`, id, app, partition)
	require.NoError(t, err)
}

// mcDump is every row of the tables as one string, by table and row.
func mcDump(t *testing.T, db *sql.DB, tables []domain.SealedTable) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, tb := range tables {
		rows, err := db.Query("SELECT * FROM " + tb.Name + " ORDER BY rowid")
		require.NoError(t, err)
		cols, err := rows.Columns()
		require.NoError(t, err)
		n := 0
		for rows.Next() {
			vals := make([]sql.NullString, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			require.NoError(t, rows.Scan(ptrs...))
			var b strings.Builder
			for i, v := range vals {
				b.WriteString(cols[i] + "=" + v.String + "\x00")
			}
			n++
			out[tb.Name+"#"+string(rune('a'+n))+"#"+vals[0].String] = b.String()
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
	}
	return out
}

// mcSealed is the sealed texts of a row.
func mcSealed(row string) []domain.Sealed {
	var out []domain.Sealed
	for _, s := range mcSealedRe.FindAllString(row, -1) {
		if v, err := domain.ParseSealed(s); err == nil {
			out = append(out, v)
		}
	}
	return out
}

// mcRun converts scope's rows to version v, in steps of one row, until the
// plane is done; it returns what changed.
func mcRun(t *testing.T, rig *sealtest.Rig, db *sql.DB, name string, tables []domain.SealedTable, env *domain.RecryptEnv) int {
	t.Helper()
	ctx := context.Background()
	plane := sqlplane.New(name, sqlite.Conn(db), tables)
	cursor, changed := "", 0
	for i := 0; i < 10000; i++ {
		res, err := plane.Step(ctx, env, cursor, 3)
		require.NoError(t, err)
		changed += res.Changed
		if res.Done {
			return changed
		}
		cursor = res.Next
	}
	t.Fatal("the plane did not finish")
	return 0
}

// mcAssertConverted holds the rows before and after to the recrypt's
// promise: every row with a text of scope has all of them at version, every
// other row is byte for byte what it was, and there are rows of both.
func mcAssertConverted(t *testing.T, before, after map[string]string, scope domain.ScopeKey, version int) (mine int) {
	t.Helper()
	keys := make([]string, 0, len(before))
	for k := range before {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	require.Equal(t, len(before), len(after))
	others := 0
	for _, k := range keys {
		var own bool
		for _, v := range mcSealed(before[k]) {
			if v.Scope == scope {
				own = true
			}
		}
		if !own {
			require.Equal(t, before[k], after[k], "row %s of another scope is untouched", k)
			others++
			continue
		}
		mine++
		for _, v := range mcSealed(after[k]) {
			if v.Scope == scope {
				require.Equal(t, version, v.Version, "row %s holds a text of the scope under an old version", k)
			}
		}
		require.NotEqual(t, before[k], after[k], "row %s was not rewritten", k)
	}
	require.Positive(t, mine, "no row of the scope")
	require.Positive(t, others, "no row of another scope")
	return mine
}
