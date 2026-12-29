package recryptmodules_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/loaapp/arbor/arbortest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/content/recrypt/sqlplane"
	"github.com/loaapp/arbor/content/sealtest"
	"github.com/loaapp/arbor/domain"
	art "github.com/loaapp/arbor/module/artifacts"
	artsealed "github.com/loaapp/arbor/module/artifacts/sealed"
	artsqlite "github.com/loaapp/arbor/module/artifacts/store/sqlite"
	mem "github.com/loaapp/arbor/module/memory"
	memsealed "github.com/loaapp/arbor/module/memory/sealed"
	memsqlite "github.com/loaapp/arbor/module/memory/store/sqlite"
	kernel "github.com/loaapp/arbor/store/sqlite"
)

var t0 = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

var sealedText = regexp.MustCompile(`enc1\.[a-z]\.[A-Za-z0-9%._~-]+\.[A-Za-z0-9_-]+`)

// world is a node's database with the kernel's session table holding two
// sessions of two partitions, and the sealing rig that knows them.
type world struct {
	db  *sql.DB
	rig *sealtest.Rig
}

func newWorld(t *testing.T) world {
	t.Helper()
	k := arbortest.OpenSQLite(t, "")
	t.Cleanup(func() { _ = k.Close() })
	for id, p := range map[string]string{"s1": "p1", "s2": "p2"} {
		_, err := k.DB().Exec(`INSERT INTO session (id, app, status, partition) VALUES (?, 'app', 'open', ?)`, id, p)
		require.NoError(t, err)
	}
	rig := sealtest.NewWith(sealtest.Sessions{App: "app", Rows: map[string]domain.Session{
		"s1": {ID: "s1", App: "app", Partition: "p1"},
		"s2": {ID: "s2", App: "app", Partition: "p2"},
	}})
	return world{db: k.DB(), rig: rig}
}

// snapshot is the raw text of the columns of a table, by row.
func snapshot(t *testing.T, db *sql.DB, table string, cols ...string) map[string]string {
	t.Helper()
	sel := make([]string, len(cols))
	for i, c := range cols {
		sel[i] = "CAST(" + c + " AS TEXT)"
	}
	rows, err := db.Query("SELECT rowid, " + strings.Join(sel, ", ") + " FROM " + table)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id int64
		vals := make([]string, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		require.NoError(t, rows.Scan(append([]any{&id}, ptrs...)...))
		out[table+"/"+itoa(id)] = strings.Join(vals, "\x00")
	}
	require.NoError(t, rows.Err())
	return out
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

// sealedOf is every sealed text in the snapshot's values, with its scope.
func sealedOf(t *testing.T, snap map[string]string) map[string][]domain.Sealed {
	t.Helper()
	out := map[string][]domain.Sealed{}
	for k, v := range snap {
		for _, s := range sealedText.FindAllString(v, -1) {
			sv, err := domain.ParseSealed(s)
			require.NoError(t, err)
			out[k] = append(out[k], sv)
		}
	}
	return out
}

// recryptScope rotates scope and walks the plane until done, twice: the
// second pass must change nothing.
func recryptScope(t *testing.T, w world, name string, tables []domain.SealedTable, scope domain.ScopeKey) {
	t.Helper()
	ctx := context.Background()
	v, err := w.rig.Fake.Rotate(ctx, scope)
	require.NoError(t, err)
	require.Equal(t, 2, v)
	w.rig.Cipher.(domain.KeyForgetter).Forget(scope)
	plane := sqlplane.New(name, kernel.Conn(w.db), tables)
	env := &domain.RecryptEnv{Scope: scope, Plan: domain.RecryptPlan{Version: 2, Digest: 1}, Cipher: w.rig.Cipher}
	for pass, wantChanged := range []bool{true, false} {
		cursor, changed := "", 0
		for i := 0; ; i++ {
			require.Less(t, i, 1000, "the walk ends")
			r, err := plane.Step(ctx, env, cursor, 3)
			require.NoError(t, err)
			changed += r.Changed
			if r.Done {
				break
			}
			cursor = r.Next
		}
		assert.Equal(t, wantChanged, changed > 0, "pass %d changed %d", pass, changed)
	}
}

func checkVersions(t *testing.T, before, after map[string]string, scope domain.ScopeKey, wantTouched int) {
	t.Helper()
	b, a := sealedOf(t, before), sealedOf(t, after)
	touched := 0
	for k, vals := range a {
		for i, sv := range vals {
			if sv.Scope == scope {
				touched++
				assert.Equal(t, 2, sv.Version, "%s: a sealed text of %s is at its newest version", k, scope)
				continue
			}
			assert.Equal(t, b[k][i], sv, "%s: a text of another scope is untouched", k)
		}
	}
	assert.Equal(t, wantTouched, touched, "the sealed texts of %s", scope)
	// the rows of other scopes are byte-identical
	for k, v := range after {
		if len(sealedOf(t, map[string]string{k: v})[k]) > 0 {
			scopes := map[domain.ScopeKey]bool{}
			for _, sv := range a[k] {
				scopes[sv.Scope] = true
			}
			if !scopes[scope] {
				assert.Equal(t, before[k], v, "%s is not of %s and is byte-identical", k, scope)
			}
		}
	}
}

func TestMemoryRecryptAgreesWithTheSealedStore(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	inner, err := memsqlite.New(w.db)
	require.NoError(t, err)
	s := memsealed.Wrap(inner, w.rig.Sealer)

	refs := []mem.Ref{
		{App: "app", Session: "s1", Among: mem.AmongAll, Key: "k1"},
		{App: "app", Session: "s2", Among: mem.AmongAll, Key: "k2"},
		{App: "app", Partition: "p1", Among: mem.AmongAll, Key: "k3"},
		{App: "app", Partition: "p2", Among: mem.AmongAll, Key: "k4"},
		{App: "app", Among: mem.AmongAll, Key: "k5"},
	}
	want := map[string]string{}
	for i, ref := range refs {
		for v := 1; v <= 2; v++ { // the second write of a session note is a revision
			text := "body of " + ref.Key + " v" + string(rune('0'+v))
			_, err := s.Put(ctx, mem.Write{Ref: ref, Description: "desc of " + ref.Key, Text: text,
				Call: mem.Call{App: "app", Session: ref.Session, By: "a1", ID: ref.Key + string(rune('0'+v)), Digest: "digest-" + ref.Key, At: t0.Add(time.Duration(i) * time.Minute)}})
			require.NoError(t, err)
			want[ref.Key] = text
		}
	}
	read := func() map[string]string {
		got := map[string]string{}
		notes, err := s.List(ctx, mem.Filter{App: "app", Sessions: []string{"s1", "s2"}, AllPartitions: true, AppWide: true})
		require.NoError(t, err)
		for _, n := range notes {
			got[n.Key] = n.Text + "|" + n.Description
		}
		return got
	}
	plain := read()
	require.Len(t, plain, 5)

	snap := func() map[string]string {
		out := snapshot(t, w.db, "memory_note", "description", "body")
		for k, v := range snapshot(t, w.db, "memory_note_revision", "description", "body") {
			out[k] = v
		}
		for k, v := range snapshot(t, w.db, "memory_call", "digest") {
			out[k] = v
		}
		return out
	}
	before := snap()
	tables := (&mem.Module{}).RecryptTables()
	// p1: s1's note and p1's note (description, body: 4), s1's two revisions (4), the four calls' digests (4)
	recryptScope(t, w, "memory", tables, domain.PartitionScope("app", "p1"))
	after := snap()
	checkVersions(t, before, after, domain.PartitionScope("app", "p1"), 12)
	assert.Equal(t, plain, read(), "the notes read as they did")
}

func TestArtifactsRecryptAgreesWithTheSealedStore(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	inner, err := artsqlite.New(w.db)
	require.NoError(t, err)
	s := artsealed.Wrap(inner, w.rig.Sealer)

	scopes := []string{art.SessionScope("s1"), art.SessionScope("s1") + "/agent:a1", art.SessionScope("s2"), art.PartitionScope("p1"), art.PartitionScope("p2"), art.ScopeApp}
	for i, sc := range scopes {
		for v := 1; v <= 2; v++ {
			_, _, err := s.Put(ctx, art.Version{
				ID:  art.ID{App: "app", Scope: sc, Kind: "doc", Name: "n"},
				Ref: "art_" + strings.Repeat(string(rune('a'+i)), 63) + string(rune('0'+v)), CreatedBy: "a1", CallID: sc + string(rune('0'+v)), CreatedAt: t0.Add(time.Duration(v) * time.Minute),
				Patch: json.RawMessage(`{"secret":"` + sc + `"}`),
			}, nil)
			require.NoError(t, err)
		}
	}
	read := func() map[string]string {
		got := map[string]string{}
		for _, sc := range scopes {
			vs, err := s.Versions(ctx, art.ID{App: "app", Scope: sc, Kind: "doc", Name: "n"})
			require.NoError(t, err)
			for _, v := range vs {
				got[sc+"@"+string(rune('0'+v.Version))] = string(v.Patch) + v.Ref
			}
		}
		return got
	}
	plain := read()
	require.Len(t, plain, 12)

	snap := func() map[string]string { return snapshot(t, w.db, "artifacts_version", "patch") }
	before := snap()
	tables := (&art.Module{}).RecryptTables()
	recryptScope(t, w, "artifacts", tables, domain.PartitionScope("app", "p1"))
	checkVersions(t, before, snap(), domain.PartitionScope("app", "p1"), 2*3) // s1, s1/agent:a1, partition:p1: two versions each
	assert.Equal(t, plain, read(), "the versions read as they did")

	// the app's own scope the same way
	before = snap()
	recryptScope(t, w, "artifacts", tables, domain.AppScope("app"))
	checkVersions(t, before, snap(), domain.AppScope("app"), 2)
	assert.Equal(t, plain, read())
}
