package arbor_test

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/sqlite"
)

// recryptCostWorld is a sealed node with one session of at least steps
// steps, each a tool call that remembers a page of text (a ledger blob a
// step), and blobs documents in the session's home, closed.
func recryptCostWorld(b testing.TB, steps, blobs int, opts ...arbortest.Option) (*recryptWorld, int) {
	b.Helper()
	clock := ciphertest.NewClock(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	source := ciphertest.NewFake(clock)
	page := strings.Repeat("the duke's ledger is in the cellar; ", 40)
	calls := 0
	all := append([]arbortest.Option{arbortest.WithSQLite(),
		arbortest.WithArborOptions(arbor.WithContentKeySource(source)),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			// the calls of this turn so far: those after the newest user message
			done := 0
			for i := len(req.Items) - 1; i >= 0; i-- {
				it := req.Items[i]
				if it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser {
					break
				}
				if it.Kind() == domain.ItemFunctionCall {
					done++
				}
			}
			calls++
			if done < 20 {
				return scripted.Calls(scripted.Call{Name: "remember", Args: map[string]any{"key": fmt.Sprintf("k%d", calls), "text": fmt.Sprintf("%s %d", page, calls)}})
			}
			return scripted.Text("done")
		})}, opts...)
	n := arbortest.New(b, all...)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(costApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
	w := &recryptWorld{n: n, source: source, app: app, sessions: map[string]string{}, homes: map[string]string{}, refs: map[string]string{}}
	w.ops = n.Identity("ops", domain.AudienceEmployee)
	w.svc = n.Identity("svc", domain.AudienceService)
	s := n.OpenAs(w.ops, app, map[string]any{"campaign": "ashfall"}).Session.ID
	w.sessions["ashfall"] = s
	// each turn is twenty steps (a tool call each) and a reply: a turn may not
	// run past the wake policy's maxSteps
	for w.stepCount(b) < steps {
		n.Say(s, "table", "remember a great deal", w.ops)
		n.WaitQuiet(s)
	}
	for i := 0; i < blobs; i++ {
		_, err := n.App.Stores.Artifacts.Put(n.Ctx, s, "text/plain", []byte(fmt.Sprintf("%s document %d", page, i)), "ops", arbortest.Start)
		require.NoError(b, err)
	}
	arbortest.CloseAndWait(b, n, s, arbortest.Caller{Identity: arbortest.Service})
	return w, w.stepCount(b)
}

func (w *recryptWorld) stepCount(b testing.TB) int {
	b.Helper()
	switch s := w.n.App.Opened.Coord.(type) {
	case *sqlite.Store:
		var c int
		require.NoError(b, s.DB().QueryRow(`SELECT COUNT(*) FROM turn_step`).Scan(&c))
		return c
	}
	conn := w.n.App.Opened.Coord.(interface{ SQLConn() domain.SQLConn }).SQLConn()
	rows, err := conn.Query(w.n.Ctx, `SELECT COUNT(*) FROM turn_step`)
	require.NoError(b, err)
	defer rows.Close()
	var c int
	for rows.Next() {
		require.NoError(b, rows.Scan(&c))
	}
	return c
}

const costApp = `import { agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'Remember everything.' }).wake('chat');

export default bundle({
  app: 'keeper',
  roots: [table],
  session: { partition: 'campaign', exposed: [table] },
  inputs: { campaign: { type: 'string' } },
  uses: { memory: { scopes: ['session/all', 'partition/all', 'app/all'] } },
});
`

// timed runs a recrypt and reports how long it took and what it did.
func (w *recryptWorld) timed(t testing.TB, label string, cmd domain.RecryptCmd) {
	t.Helper()
	start := time.Now()
	ans := w.recrypt(t, cmd)
	took := time.Since(start)
	var read, changed, swept int64
	for _, c := range ans.Totals {
		read += c.Read
		changed += c.Changed
		swept += c.Swept
	}
	t.Logf("recrypt %-22s %8s   read %6d  changed %6d  swept %6d  %v", label, took.Round(time.Millisecond), read, changed, swept, ans.Totals)
}

// BenchmarkRecryptThousandSteps measures the recrypt of one closed session of
// a thousand steps and its blobs on the local profile's SQLite, once with a
// rotation (everything sealed again under a new key version) and once with a
// replaced digest key too (every blob and ref named again). Run it by name:
//
//	go test -run '^$' -bench RecryptThousandSteps -benchtime 1x .
func BenchmarkRecryptThousandSteps(b *testing.B) {
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		w, steps := recryptCostWorld(b, 1000, 100)
		require.GreaterOrEqual(b, steps, 1000)
		b.Logf("a session of %d steps", steps)
		b.StartTimer()
		w.timed(b, "rotate", domain.RecryptCmd{Partition: "ashfall", Rotate: true})
		w.timed(b, "rotate + replace digest", domain.RecryptCmd{Partition: "ashfall", Rotate: true, ReplaceDigestKey: true})
		b.StopTimer()
		w.check(b)
	}
}
