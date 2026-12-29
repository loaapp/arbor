package recryptmodules_test

import (
	"context"
	"database/sql"
	"github.com/loaapp/arbor/arbortest"
	"regexp"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/recrypt/sqlplane"
	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/sqlite"
)

var osxSealed = regexp.MustCompile(`enc1\.[a-z]\.[A-Za-z0-9%._~-]+\.[A-Za-z0-9_-]+`)

// osxKernel opens the kernel's SQLite store in a file of its own (the
// session table the modules' Where clauses select from) and returns its
// database handle.
func osxKernel(t *testing.T, sessions map[string][2]string) *sql.DB {
	t.Helper()
	k := arbortest.OpenSQLite(t, "")
	t.Cleanup(func() { _ = k.Close() })
	for id, ap := range sessions {
		_, err := k.DB().Exec(`INSERT INTO session (id, app, partition, status) VALUES (?, ?, ?, 'open')`, id, ap[0], ap[1])
		require.NoError(t, err)
	}
	return k.DB()
}

// osxSessionRig is a rig whose sessions are the given ones (id: {app, partition}).
func osxSessionRig(sessions map[string][2]string) *sealtest.Rig {
	rows := map[string]domain.Session{}
	for id, ap := range sessions {
		rows[id] = domain.Session{ID: id, App: ap[0], Partition: ap[1]}
	}
	return sealtest.NewWith(sealtest.Sessions{App: "app", Partition: "p1", Rows: rows})
}

// osxTexts are the sealed texts the module's tables hold in their columns,
// by table, row position and column, in a stable order.
func osxTexts(t *testing.T, db *sql.DB, tables []domain.SealedTable) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, tb := range tables {
		for _, c := range tb.Columns {
			key := ""
			for i, k := range tb.Key {
				if i > 0 {
					key += " || ',' || "
				}
				key += "CAST(" + k.Name + " AS TEXT)"
			}
			rows, err := db.Query(`SELECT CAST(` + c.Name + ` AS TEXT), ` + key + ` FROM ` + tb.Name)
			require.NoError(t, err)
			for rows.Next() {
				var text, k1 string
				require.NoError(t, rows.Scan(&text, &k1))
				for i, m := range osxSealed.FindAllString(text, -1) {
					out[tb.Name+"/"+c.Name+"/"+k1+"/"+string(rune('a'+i))] = m
				}
			}
			require.NoError(t, rows.Err())
			require.NoError(t, rows.Close())
		}
	}
	return out
}

func osxVersion(t *testing.T, text string) (domain.ScopeKey, int) {
	t.Helper()
	s, err := domain.ParseSealed(text)
	require.NoError(t, err)
	return s.Scope, s.Version
}

// osxRecrypt rotates scope's data key, drops the cached key, and walks the
// tables to the end; a second walk must change nothing. It then holds that
// every text of scope is at version 2 and every other text is untouched.
func osxRecrypt(t *testing.T, rig *sealtest.Rig, db *sql.DB, name string, tables []domain.SealedTable, scope domain.ScopeKey) {
	t.Helper()
	ctx := context.Background()
	before := osxTexts(t, db, tables)
	v, err := rig.Fake.Rotate(ctx, scope)
	require.NoError(t, err)
	require.Equal(t, 2, v)
	rig.Cipher.(domain.KeyForgetter).Forget(scope)

	plane := sqlplane.New(name, sqlite.Conn(db), tables)
	env := &domain.RecryptEnv{Scope: scope, Plan: domain.RecryptPlan{Version: 2, Digest: 1}, Cipher: rig.Cipher}
	walk := func() (read, changed int) {
		cursor := ""
		for i := 0; i < 1000; i++ {
			res, err := plane.Step(ctx, env, cursor, 1000)
			require.NoError(t, err)
			read += res.Read
			changed += res.Changed
			if res.Done {
				return
			}
			cursor = res.Next
		}
		t.Fatal("the walk did not end")
		return
	}
	read, changed := walk()
	assert.Positive(t, read)
	assert.Positive(t, changed, "something of %s is re-sealed", scope)
	_, changed = walk()
	assert.Zero(t, changed, "a second pass changes nothing")

	after := osxTexts(t, db, tables)
	require.Len(t, after, len(before))
	keys := make([]string, 0, len(before))
	for k := range before {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	seen := 0
	for _, k := range keys {
		s, _ := osxVersion(t, before[k])
		if s == scope {
			seen++
			as, av := osxVersion(t, after[k])
			assert.Equal(t, scope, as, k)
			assert.Equal(t, 2, av, "%s is sealed under version 2", k)
		} else {
			assert.Equal(t, before[k], after[k], "%s is of another scope and is left as it was", k)
		}
	}
	assert.Positive(t, seen, "the tables hold sealed text of %s", scope)
}
