package arbor_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/content/recrypt"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/usecase"
)

// recryptWorld is a sealed node with two partitions that each hold sealed
// rows of every plane: a closed session with a reply, the partition's notes
// and documents, a blob in the quality module's home, and the app's own note.
type recryptWorld struct {
	n        *arbortest.Node
	source   *ciphertest.Fake
	app      string
	sessions map[string]string // partition -> session
	homes    map[string]string // partition -> its quality home
	refs     map[string]string // partition -> the blob's ref in it
	ops, svc arbortest.Caller
}

const recryptPlant = "PLANT-the duke's ledger is in the cellar"

// newRecryptWorld boots a sealed node (on SQLite unless opts say another
// store) and fills it.
func newRecryptWorld(t testing.TB, opts ...arbortest.Option) *recryptWorld {
	t.Helper()
	clock := ciphertest.NewClock(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	source := ciphertest.NewFake(clock)
	all := append([]arbortest.Option{arbortest.WithSQLite(),
		arbortest.WithArborOptions(arbor.WithContentKeySource(source)),
		arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text(recryptPlant) })}, opts...)
	n := arbortest.New(t, all...)
	require.NotNil(t, n.App.Content)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(arbortest.KeeperApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
	w := &recryptWorld{n: n, source: source, app: app, sessions: map[string]string{}, homes: map[string]string{}, refs: map[string]string{}}
	w.ops = n.Identity("ops", domain.AudienceEmployee)
	w.svc = n.Identity("svc", domain.AudienceService)
	put := func(path, body, contentType string) {
		t.Helper()
		req, err := http.NewRequestWithContext(n.Ctx, http.MethodPut, n.URL()+"/v1/apps/"+app+"/m/"+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+w.ops.Token)
		req.Header.Set("Content-Type", contentType)
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		require.Less(t, res.StatusCode, 300, "PUT %s: %s", path, b)
	}
	for _, p := range []string{"ashfall", "emberfall"} {
		s := n.OpenAs(w.ops, app, map[string]any{"campaign": p}).Session.ID
		w.sessions[p] = s
		put("memory/notes/scene?session="+s, `{"text":"`+recryptPlant+` (session `+p+`)","scope":"session/all"}`, "application/json")
		put("artifacts/items/scene/now?session="+s, recryptPlant+" (scene "+p+")", "text/markdown")
		put("memory/notes/world?partition="+p, `{"text":"`+recryptPlant+` (world `+p+`)","scope":"partition/all"}`, "application/json")
		root := n.Say(s, "table", "tell me a secret", w.ops)
		n.WaitLedger(s, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 1 })
		home := quality.Home(app, p)
		a, err := n.App.Stores.Artifacts.Put(n.Ctx, home, "text/plain", []byte(recryptPlant+" "+p), "ops", arbortest.Start)
		require.NoError(t, err)
		w.homes[p], w.refs[p] = home, a.Ref
	}
	put("memory/notes/rules?session="+w.sessions["ashfall"], `{"text":"`+recryptPlant+` (the app's rules)","scope":"app/all"}`, "application/json")
	for _, s := range w.sessions {
		arbortest.CloseAndWait(t, n, s, arbortest.Caller{Identity: arbortest.Service})
	}
	return w
}

// scopeOf is the partition's content scope, or the app's.
func (w *recryptWorld) scopeOf(p string) domain.ScopeKey {
	if p == "" {
		return domain.AppScope(w.app)
	}
	return domain.PartitionScope(w.app, p)
}

var recryptSealed = regexp.MustCompile(`enc1\.[a-z]\.[A-Za-z0-9%._~-]+\.[A-Za-z0-9_-]+`)

// dump is every row of every table of the node's database as text, by table:
// what a copy of the volume is made of.
func (w *recryptWorld) dump(t testing.TB) map[string][]string {
	t.Helper()
	switch s := w.n.App.Opened.Coord.(type) {
	case *sqlite.Store:
		return sqliteDump(t, s.DB())
	case *postgres.CoordinationStore:
		out := map[string][]string{}
		rows, err := s.Pool().Query(w.n.Ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'`)
		require.NoError(t, err)
		var names []string
		for rows.Next() {
			var name string
			require.NoError(t, rows.Scan(&name))
			names = append(names, name)
		}
		rows.Close()
		for _, name := range names {
			rs, err := s.Pool().Query(w.n.Ctx, `SELECT CAST(t AS TEXT) FROM "`+name+`" t`)
			require.NoError(t, err)
			for rs.Next() {
				var row string
				require.NoError(t, rs.Scan(&row))
				out[name] = append(out[name], row)
			}
			rs.Close()
		}
		return out
	}
	require.FailNow(t, "the node's kernel is neither SQLite nor PostgreSQL")
	return nil
}

func sqliteDump(t testing.TB, db *sql.DB) map[string][]string {
	t.Helper()
	tables, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	require.NoError(t, err)
	var names []string
	for tables.Next() {
		var name string
		require.NoError(t, tables.Scan(&name))
		names = append(names, name)
	}
	require.NoError(t, tables.Close())
	out := map[string][]string{}
	for _, name := range names {
		rows, err := db.Query(`SELECT * FROM "` + name + `"`)
		require.NoError(t, err)
		cols, err := rows.Columns()
		require.NoError(t, err)
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			require.NoError(t, rows.Scan(ptrs...))
			var row strings.Builder
			for _, v := range vals {
				switch x := v.(type) {
				case string:
					row.WriteString(x)
				case []byte:
					row.Write(x)
				}
				row.WriteByte('\x1f')
			}
			out[name] = append(out[name], row.String())
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
	}
	return out
}

// sealedByScope is every sealed text of the database whose key is in scope,
// by table, in a stable order.
func (w *recryptWorld) sealedByScope(t testing.TB, p string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for table, rows := range w.dump(t) {
		for _, row := range rows {
			for _, text := range recryptSealed.FindAllString(row, -1) {
				sv, err := domain.ParseSealed(text)
				require.NoError(t, err)
				if sv.Scope == w.scopeOf(p) {
					out[table] = append(out[table], text)
				}
			}
		}
	}
	for _, texts := range out {
		sort.Strings(texts)
	}
	return out
}

// blobs is every blob of the partition's homes (its sessions and the modules'),
// by home and ref, as stored: the sealed bytes the volume holds.
func (w *recryptWorld) blobs(t testing.TB, p string) map[string]string {
	t.Helper()
	out := map[string]string{}
	homes := []string{w.sessions[p], quality.Home(w.app, p)}
	for _, home := range homes {
		recs, err := w.n.App.Stores.Artifacts.List(w.n.Ctx, home)
		require.NoError(t, err)
		for _, r := range recs {
			out[home+"|"+r.Ref] = r.Mime
		}
	}
	return out
}

// recrypt runs the command to its end, moving the clock past the settle phase
// when the job waits for the other nodes' key caches.
func (w *recryptWorld) recrypt(t testing.TB, cmd domain.RecryptCmd) domain.RecryptAnswer {
	t.Helper()
	cmd.App = w.app
	var ans domain.RecryptAnswer
	var trail []string
	for i := 0; i < 400; i++ {
		var err error
		ans, err = w.n.App.Recrypt.Do(w.n.Ctx, cmd)
		require.NoError(t, err)
		if ans.Done {
			return ans
		}
		trail = append(trail, fmt.Sprintf("%s plane=%s read=%d changed=%d swept=%d totals=%v", ans.Phase, ans.Plane, ans.Read, ans.Changed, ans.Swept, ans.Totals))
		if len(trail) > 6 {
			trail = trail[1:]
		}
		if !ans.Until.IsZero() {
			w.n.Clock.Advance(ans.Until.Sub(w.n.Clock.Now()) + time.Second)
		}
		cmd.Rotate, cmd.ReplaceDigestKey = false, false
	}
	require.FailNow(t, "the recrypt did not finish", "the last answers: %v", trail)
	return ans
}

// check runs the consistency checker over everything and wants no findings.
func (w *recryptWorld) check(t testing.TB) {
	t.Helper()
	var findings []domain.CheckFinding
	after := ""
	for i := 0; i < 1000; i++ {
		rep, err := w.n.App.CheckConsistency.Do(w.svc.Context(w.n.Ctx), usecase.CheckCmd{After: after})
		require.NoError(t, err)
		findings = append(findings, rep.Findings...)
		if rep.Next == "" {
			break
		}
		after = rep.Next
	}
	assert.Empty(t, findings, "the consistency checker finds nothing wrong")
}

func ledgerText(r usecase.ReadLedgerResult) string {
	b, _ := json.Marshal(r)
	return string(b)
}

// ---- the scenarios ----------------------------------------------------------------------

// Red first (the brief's own): rotate, recrypt, destroy the old version, read.
func recryptRotateScenario(t *testing.T, w *recryptWorld) {
	before := w.sealedByScope(t, "ashfall")
	require.NotEmpty(t, before)
	for _, texts := range before {
		for _, text := range texts {
			sv, _ := domain.ParseSealed(text)
			require.Equal(t, 1, sv.Version)
		}
	}
	emberSealed := w.sealedByScope(t, "emberfall")
	appSealed := w.sealedByScope(t, "")
	emberBlobs := w.blobs(t, "emberfall")
	require.NotEmpty(t, emberSealed)
	require.NotEmpty(t, appSealed)

	ans := w.recrypt(t, domain.RecryptCmd{Partition: "ashfall", Rotate: true, Budget: 7})
	assert.True(t, ans.Done)
	assert.Equal(t, 2, ans.Plan.Version)

	after := w.sealedByScope(t, "ashfall")
	require.NotEmpty(t, after)
	for table, texts := range after {
		for _, text := range texts {
			sv, _ := domain.ParseSealed(text)
			assert.Equal(t, 2, sv.Version, "%s: a sealed text of the partition is under the new version", table)
		}
	}
	assert.Equal(t, emberSealed, w.sealedByScope(t, "emberfall"), "another partition's sealed rows are not touched, byte for byte")
	assert.Equal(t, appSealed, w.sealedByScope(t, ""), "nor are the app's own")
	assert.Equal(t, emberBlobs, w.blobs(t, "emberfall"))

	st, err := w.n.App.Recrypt.Status(w.n.Ctx, domain.RecryptScope{App: w.app, Partition: "ashfall"})
	require.NoError(t, err)
	assert.Zero(t, st.Held.Versions[1], "nothing the scope holds is under version 1")
	assert.Positive(t, st.Held.Versions[2])
	require.NoError(t, w.n.App.Recrypt.Retire(w.n.Ctx, domain.RetireCmd{App: w.app, Partition: "ashfall", Version: 1}))
	_, err = w.source.DataKey(w.n.Ctx, w.scopeOf("ashfall"), 1)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "version 1 is gone")

	// it all still reads, through the node
	ledger := w.n.WaitLedger(w.sessions["ashfall"], func(usecase.ReadLedgerResult) bool { return true })
	assert.Contains(t, ledgerText(ledger), "PLANT")
	_, data, err := w.n.App.Stores.Artifacts.Get(w.n.Ctx, w.homes["ashfall"], w.refs["ashfall"])
	require.NoError(t, err)
	assert.Contains(t, string(data), "PLANT")
	emberLedger := w.n.WaitLedger(w.sessions["emberfall"], func(usecase.ReadLedgerResult) bool { return true })
	assert.Contains(t, ledgerText(emberLedger), "PLANT")
	w.check(t)
}

var recryptHex = regexp.MustCompile(`[0-9a-f]{64}`)

// A replaced digest key leaves nothing naming an old ref: every blob of the
// scope is named by the new generation's digest of what it holds, and no row,
// note, archive or opened view of the scope holds an old name.
func recryptReplaceScenario(t *testing.T, w *recryptWorld) {
	ctx := w.n.Ctx
	// one of the partition's sessions is archived: its rows leave the kernel
	// for a file in its home, which names its documents too
	_, err := arbortest.ArchiveAs(ctx, w.n.App, w.sessions["ashfall"])
	require.NoError(t, err)

	oldBlobs := w.blobs(t, "ashfall")
	require.NotEmpty(t, oldBlobs)
	old := map[string]bool{}
	for k := range oldBlobs {
		ref := k[strings.Index(k, "|")+1:]
		old[strings.TrimPrefix(ref, "art_")] = true
	}
	emberSealed := w.sealedByScope(t, "emberfall")
	emberBlobs := w.blobs(t, "emberfall")

	ans := w.recrypt(t, domain.RecryptCmd{Partition: "ashfall", Rotate: true, ReplaceDigestKey: true, Budget: 11})
	require.True(t, ans.Done)
	assert.Equal(t, 2, ans.Plan.Digest)
	assert.Equal(t, 1, ans.Plan.FromDigest)

	// the blobs: each is named by the new key's digest of what it holds
	scope := w.scopeOf("ashfall")
	newBlobs := w.blobs(t, "ashfall")
	assert.Len(t, newBlobs, len(oldBlobs), "every blob moved to its new name, the old ones deleted")
	for k := range newBlobs {
		home, ref, _ := strings.Cut(k, "|")
		assert.False(t, old[strings.TrimPrefix(ref, "art_")], "%s still holds an old ref %s", home, ref)
		_, data, err := w.n.App.Stores.Artifacts.Get(ctx, home, ref)
		require.NoError(t, err)
		d, err := w.n.App.Content.Digest(ctx, scope, data)
		require.NoError(t, err)
		assert.Equal(t, "art_"+d, ref, "a blob is named by the digest of its plaintext")
	}
	// the rows: no table of the database holds an old name, in clear
	for table, rows := range w.dump(t) {
		for _, row := range rows {
			for _, tok := range recryptHex.FindAllString(row, -1) {
				assert.False(t, old[tok], "%s holds the old name %s", table, tok)
			}
		}
	}
	// opened views: the ledger, the session row (its archive's ref)
	var views []string
	for _, p := range []string{"ashfall"} {
		ledger := w.n.WaitLedger(w.sessions[p], func(usecase.ReadLedgerResult) bool { return true })
		views = append(views, ledgerText(ledger))
		sess, err := w.n.App.Stores.Coord.GetSession(ctx, w.sessions[p])
		require.NoError(t, err)
		b, _ := json.Marshal(sess)
		views = append(views, string(b))
	}
	assert.Contains(t, views[0], "PLANT", "the archived session still reads")
	for _, v := range views {
		for _, tok := range recryptHex.FindAllString(v, -1) {
			assert.False(t, old[tok], "an opened view names the old ref %s", tok)
		}
	}
	// nothing of the other partition moved
	assert.Equal(t, emberSealed, w.sealedByScope(t, "emberfall"))
	assert.Equal(t, emberBlobs, w.blobs(t, "emberfall"))
	_, data, err := w.n.App.Stores.Artifacts.Get(ctx, w.homes["emberfall"], w.refs["emberfall"])
	require.NoError(t, err)
	assert.Contains(t, string(data), "PLANT")

	st, err := w.n.App.Recrypt.Status(ctx, domain.RecryptScope{App: w.app, Partition: "ashfall"})
	require.NoError(t, err)
	assert.Zero(t, st.Held.Digests[1])
	assert.Positive(t, st.Held.Digests[2])
	require.NoError(t, w.n.App.Recrypt.Retire(ctx, domain.RetireCmd{App: w.app, Partition: "ashfall", Digest: 1}))
	require.NoError(t, w.n.App.Recrypt.Retire(ctx, domain.RetireCmd{App: w.app, Partition: "ashfall", Version: 1}))
	_, err = w.source.DigestKey(ctx, scope, 1)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "generation 1 is gone")
	w.check(t)
}

func TestARecryptMovesAScopeOffItsOldKeyVersion(t *testing.T) {
	recryptRotateScenario(t, newRecryptWorld(t))
}

func TestAReplacedDigestKeyLeavesNothingNamingTheOldRefs(t *testing.T) {
	recryptReplaceScenario(t, newRecryptWorld(t))
}

// A version a row still names is not retired; a job in progress keeps its
// cursor in the secret plane and is not disturbed by a retirement.
func TestARetirementIsRefusedWhileSomethingNamesTheVersion(t *testing.T) {
	w := newRecryptWorld(t)
	ctx := w.n.Ctx
	scope := domain.RecryptScope{App: w.app, Partition: "ashfall"}
	// the key is rotated at the source and nothing recrypted: rows still name version 1
	_, err := w.source.Rotate(ctx, w.scopeOf("ashfall"))
	require.NoError(t, err)
	err = w.n.App.Recrypt.Retire(ctx, domain.RetireCmd{App: w.app, Partition: "ashfall", Version: 1})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeRecryptInUse), "%v", err)
	_, err = w.source.DataKey(ctx, w.scopeOf("ashfall"), 1)
	require.NoError(t, err, "a refused retirement destroys nothing")

	// begin the recrypt and stop after one small batch: the node keeps where it is
	ans, err := w.n.App.Recrypt.Do(ctx, domain.RecryptCmd{App: w.app, Partition: "ashfall", Budget: 3})
	require.NoError(t, err)
	require.False(t, ans.Done)
	raw, ver, err := w.n.App.SecretPlane.NodeValue(ctx, recrypt.JobName(scope))
	require.NoError(t, err)
	assert.Positive(t, ver)
	assert.Contains(t, raw, `"phase":"convert"`)
	assert.Contains(t, raw, `"cursor"`, "the job keeps where the walk is")
	assert.NotContains(t, raw, "enc1.", "the job holds no content")
	err = w.n.App.Recrypt.Retire(ctx, domain.RetireCmd{App: w.app, Partition: "ashfall", Version: 1})
	assert.True(t, domain.HasCode(err, domain.CodeRecryptRunning), "a job is unfinished: %v", err)

	w.recrypt(t, domain.RecryptCmd{Partition: "ashfall"})
	err = w.n.App.Recrypt.Retire(ctx, domain.RetireCmd{App: w.app, Partition: "ashfall", Version: 2})
	assert.True(t, domain.HasCode(err, domain.CodeRecryptInUse), "the current version is never retired: %v", err)
	require.NoError(t, w.n.App.Recrypt.Retire(ctx, domain.RetireCmd{App: w.app, Partition: "ashfall", Version: 1}))
}

// Two calls never work one scope: while one holds the lease the other is
// refused, retryably.
func TestTwoRecryptCallsNeverWorkOneScope(t *testing.T) {
	w := newRecryptWorld(t)
	ctx := w.n.Ctx
	ans, err := w.n.App.Recrypt.Do(ctx, domain.RecryptCmd{App: w.app, Partition: "ashfall", Rotate: true})
	require.NoError(t, err)
	// a node took the lease and died: put its holder into the job record
	name := recrypt.JobName(domain.RecryptScope{App: w.app, Partition: "ashfall"})
	raw, ver, err := w.n.App.SecretPlane.NodeValue(ctx, name)
	require.NoError(t, err)
	var job domain.RecryptJob
	require.NoError(t, json.Unmarshal([]byte(raw), &job))
	job.Holder, job.LeaseUntil = "node-dead/1", w.n.Clock.Now().Add(2*time.Minute)
	b, _ := json.Marshal(job)
	_, err = w.n.App.SecretPlane.NodePutIf(ctx, name, string(b), "test", ver)
	require.NoError(t, err)

	_, err = w.n.App.Recrypt.Do(ctx, domain.RecryptCmd{App: w.app, Partition: "ashfall"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeRecryptRunning), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	// another scope is not held by it
	_, err = w.n.App.Recrypt.Do(ctx, domain.RecryptCmd{App: w.app, Partition: "emberfall", Budget: 1})
	require.NoError(t, err)

	// the lease lapses with the node that held it: the job resumes
	w.n.Clock.Advance(ans.Until.Sub(w.n.Clock.Now()) + 3*time.Minute)
	done := w.recrypt(t, domain.RecryptCmd{Partition: "ashfall"})
	assert.True(t, done.Done)
}

var _ = context.Background

// A job survives a node's restart: the cursor is in the secret plane, so a
// node of the same stores finishes what the stopped one began, and the scope
// ends as a job that never stopped leaves it.
func TestARecryptResumesOnANewNodeOfTheSameStores(t *testing.T) {
	coord := arbortest.OpenSQLite(t, "")
	eph, arts := memory.NewEphemeralStore(), memory.NewArtifactStore()
	stores := arbortest.WithArborOptions(arbor.WithStores(coord, eph, arts, nil))
	w := newRecryptWorld(t, stores)
	emberSealed := w.sealedByScope(t, "emberfall")

	ans, err := w.n.App.Recrypt.Do(w.n.Ctx, domain.RecryptCmd{App: w.app, Partition: "ashfall", Rotate: true, Budget: 5})
	require.NoError(t, err)
	require.False(t, ans.Done)
	w.n.Clock.Advance(ans.Until.Sub(w.n.Clock.Now()) + time.Second)
	ans, err = w.n.App.Recrypt.Do(w.n.Ctx, domain.RecryptCmd{App: w.app, Partition: "ashfall", Budget: 5})
	require.NoError(t, err)
	require.False(t, ans.Done, "five rows are not the scope")
	w.n.Stop()

	n2 := arbortest.New(t, arbortest.WithSQLite(), stores, arbortest.WithArborOptions(arbor.WithContentKeySource(w.source)))
	w2 := *w
	w2.n = n2
	done := w2.recrypt(t, domain.RecryptCmd{Partition: "ashfall"})
	assert.True(t, done.Done)
	for table, texts := range w2.sealedByScope(t, "ashfall") {
		for _, text := range texts {
			sv, _ := domain.ParseSealed(text)
			assert.Equal(t, 2, sv.Version, table)
		}
	}
	assert.Equal(t, emberSealed, w2.sealedByScope(t, "emberfall"))
	w2.check(t)
}
