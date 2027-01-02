package arbor_test

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	contentcipher "github.com/loaapp/arbor/content/cipher"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ciphertest"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/usecase"
)

var sealedText = regexp.MustCompile(`enc1\.[a-z]\.[A-Za-z0-9%._~-]+\.[A-Za-z0-9_-]+`)

// sealedValues is every sealed text a database holds, by the table it sits in:
// what a copy of the volume, a backup, is made of.
func sealedValues(t *testing.T, db *sql.DB) map[string][]string {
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
			for _, v := range vals {
				switch x := v.(type) {
				case string:
					out[name] = append(out[name], sealedText.FindAllString(x, -1)...)
				case []byte:
					out[name] = append(out[name], sealedText.FindAllString(string(x), -1)...)
				}
			}
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
	}
	return out
}

const erasePlant = "PLANT-the duke's ledger is in the cellar"

// A partition's erase is key destruction for what the partition sealed,
// whichever key source seals it (docs/2026-12-26-design-content-encryption.md
// §14, finding of C7): the node uses one source for the secret plane and for
// content unless an embedder gives a second, and an erase destroys the scope
// in both, so a copy of the volume taken before the erase (its kernel rows, its
// module rows, its ephemeral values, its blobs) cannot be opened after it,
// while another partition's copy still opens.
func TestAPartitionEraseDestroysItsContentKeyWhateverSourceSealsIt(t *testing.T) {
	configs := []struct {
		name string
		opts func(clock domain.Clock) ([]arbor.Option, func(*arbor.Config))
	}{
		{"the secret plane's cipher alone: one source for both", func(clock domain.Clock) ([]arbor.Option, func(*arbor.Config)) {
			return []arbor.Option{arbor.WithCipher(secrets.CipherOver(ciphertest.NewFake(clock), clock))}, nil
		}},
		{"a root key: the envelope cipher for both", func(clock domain.Clock) ([]arbor.Option, func(*arbor.Config)) {
			env := func(name string) (string, bool) {
				if name == "ROOT" {
					return "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=", true
				}
				return "", false
			}
			return []arbor.Option{arbor.WithEnvLookup(env)}, func(c *arbor.Config) { c.MasterKeyRef = "${ROOT}" }
		}},
		{"a second source for content: the erase destroys both", func(clock domain.Clock) ([]arbor.Option, func(*arbor.Config)) {
			return []arbor.Option{
				arbor.WithContentKeySource(ciphertest.NewFake(clock)),
				arbor.WithCipher(secrets.CipherOver(ciphertest.NewFake(clock), clock)),
			}, nil
		}},
		{"a content cipher of the embedder's, apart from the secret plane's", func(clock domain.Clock) ([]arbor.Option, func(*arbor.Config)) {
			return []arbor.Option{
				arbor.WithContentCipher(contentcipher.New(ciphertest.NewFake(clock), clock)),
				arbor.WithCipher(secrets.CipherOver(ciphertest.NewFake(clock), clock)),
			}, nil
		}},
	}
	for _, c := range configs {
		t.Run(c.name, func(t *testing.T) {
			clock := ciphertest.NewClock(time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
			opts, cfg := c.opts(clock)
			testopts := []arbortest.Option{arbortest.WithSQLite(), arbortest.WithArborOptions(opts...),
				arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text(erasePlant) })}
			if cfg != nil {
				testopts = append(testopts, arbortest.WithConfig(cfg))
			}
			n := arbortest.New(t, testopts...)
			require.NotNil(t, n.App.Content, "the node seals content")

			app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(arbortest.KeeperApp)}})
			n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
			ops := n.Identity("ops", domain.AudienceEmployee)
			svc := n.Identity("svc", domain.AudienceService)
			open := func(campaign string) string {
				t.Helper()
				return n.OpenAs(ops, app, map[string]any{"campaign": campaign}).Session.ID
			}
			ash, ember := open("ashfall"), open("emberfall")
			call := func(path, body, contentType string) {
				t.Helper()
				req, err := http.NewRequestWithContext(n.Ctx, http.MethodPut, n.URL()+"/v1/apps/"+app+"/m/"+path, strings.NewReader(body))
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+ops.Token)
				req.Header.Set("Content-Type", contentType)
				res, err := http.DefaultClient.Do(req)
				require.NoError(t, err)
				defer res.Body.Close()
				b, _ := io.ReadAll(res.Body)
				require.Less(t, res.StatusCode, 300, "PUT %s: %s", path, b)
			}
			for _, s := range []string{ash, ember} {
				call("memory/notes/scene?session="+s, `{"text":"`+erasePlant+` (session)","scope":"session/all"}`, "application/json")
				call("artifacts/items/scene/now?session="+s, erasePlant+" (scene)", "text/markdown")
			}
			call("memory/notes/world?partition=ashfall", `{"text":"`+erasePlant+` (ash)","scope":"partition/all"}`, "application/json")
			call("memory/notes/world?partition=emberfall", `{"text":"`+erasePlant+` (ember)","scope":"partition/all"}`, "application/json")
			call("memory/notes/rules?session="+ash, `{"text":"`+erasePlant+` (app)","scope":"app/all"}`, "application/json")
			for _, s := range []string{ash, ember} {
				root := n.Say(s, "table", "tell me a secret", ops)
				n.WaitLedger(s, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 1 })
			}
			// blobs of the partitions' own homes (an erase's purge does not reach them)
			homes := map[string]string{"ashfall": quality.Home(app, "ashfall"), "emberfall": quality.Home(app, "emberfall")}
			refs := map[string]string{}
			for p, home := range homes {
				a, err := n.App.Stores.Artifacts.Put(n.Ctx, home, "text/plain", []byte(erasePlant+" "+p), "ops", arbortest.Start)
				require.NoError(t, err)
				refs[p] = a.Ref
			}
			for _, s := range []string{ash, ember} {
				arbortest.CloseAndWait(t, n, s, arbortest.Caller{Identity: arbortest.Service})
				n.WaitAtRest(s) // the pump's appends to the streams read below are made
			}

			// the copy of the volume: every sealed text in the database, and in the
			// ephemeral store as a Redis dump holds it
			db := n.App.Opened.Coord.(*sqlite.Store).DB()
			backup := sealedValues(t, db)
			for _, s := range []string{ash, ember} {
				for _, root := range n.Roots(s) {
					for _, key := range []domain.Key{domain.OutboxStreamKey(s, root), domain.DeltaStreamKey(s, root)} {
						b, err := n.App.Opened.Ephemeral.ReadStreams(n.Ctx, []domain.StreamRead{{Key: key}}, 1000, false, n.Clock.Now())
						require.NoError(t, err)
						for _, st := range b {
							for _, e := range st.Entries {
								for _, v := range e.Fields {
									backup["ephemeral:"+key.Name] = append(backup["ephemeral:"+key.Name], sealedText.FindAllString(v, -1)...)
								}
							}
						}
					}
				}
			}
			byPartition := func(p string) (n int, tables map[string]bool) {
				tables = map[string]bool{}
				for table, texts := range backup {
					for _, text := range texts {
						sv, err := domain.ParseSealed(text)
						require.NoError(t, err)
						if strings.Contains(string(sv.Scope), "/partition/"+p) {
							n++
							tables[table] = true
						}
					}
				}
				return n, tables
			}
			ashN, ashTables := byPartition("ashfall")
			require.Positive(t, ashN, "the partition sealed something")
			var kernel, module, ephemeral bool
			for table := range ashTables {
				switch {
				case strings.HasPrefix(table, "ephemeral:"):
					ephemeral = true
				case strings.HasPrefix(table, "memory_"):
					module = true
				case strings.HasPrefix(table, "turn_step"), strings.HasPrefix(table, "message"), strings.HasPrefix(table, "agent"), strings.HasPrefix(table, "ledger"), strings.HasPrefix(table, "session"), strings.HasPrefix(table, "outbox"):
					kernel = true
				}
			}
			assert.True(t, kernel, "a kernel table holds the partition's sealed rows: %v", ashTables)
			assert.True(t, module, "a module's table holds them: %v", ashTables)
			assert.True(t, ephemeral, "the ephemeral store holds them: %v", ashTables)
			emberN, _ := byPartition("emberfall")
			require.Positive(t, emberN)

			state := func(text string) string {
				sv, err := domain.ParseSealed(text)
				require.NoError(t, err)
				// a key that is there refuses the probe's class, not the key
				_, err = n.App.Content.Open(n.Ctx, sv.Scope, "probe", text)
				switch {
				case domain.HasCode(err, domain.CodeCipherKey):
					return "destroyed"
				case domain.HasCode(err, domain.CodeContentOpen):
					return "alive"
				}
				return "unexpected: " + err.Error()
			}
			for _, texts := range backup {
				for _, text := range texts {
					sv, _ := domain.ParseSealed(text)
					if strings.Contains(string(sv.Scope), "/partition/") {
						require.Equal(t, "alive", state(text), "before the erase %s opens to its key", sv.Scope)
					}
				}
			}

			_, err := n.App.ErasePartition.Do(svc.Context(n.Ctx), usecase.ErasePartitionCmd{App: app, Partition: "ashfall"})
			require.NoError(t, err)

			destroyed, alive := 0, 0
			for table, texts := range backup {
				for _, text := range texts {
					sv, _ := domain.ParseSealed(text)
					switch {
					case strings.Contains(string(sv.Scope), "/partition/ashfall"):
						assert.Equal(t, "destroyed", state(text), "%s: the erased partition's value (%s) no longer opens", table, sv.Scope)
						destroyed++
					default:
						assert.Equal(t, "alive", state(text), "%s: %s still opens", table, sv.Scope)
						alive++
					}
				}
			}
			assert.Positive(t, destroyed)
			assert.Positive(t, alive, "another partition's, and the app's own, stay readable")
			_, _, err = n.App.Stores.Artifacts.Get(n.Ctx, homes["ashfall"], refs["ashfall"])
			assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "the partition's blob: %v", err)
			_, data, err := n.App.Stores.Artifacts.Get(n.Ctx, homes["emberfall"], refs["emberfall"])
			require.NoError(t, err)
			assert.Contains(t, string(data), "PLANT")
			// the other partition's rows read through the node
			_, err = n.App.Stores.Coord.GetSession(n.Ctx, ember)
			require.NoError(t, err)
			var ledger usecase.ReadLedgerResult
			ledger = n.WaitLedger(ember, func(usecase.ReadLedgerResult) bool { return true })
			raw, _ := json.Marshal(ledger)
			assert.Contains(t, string(raw), "PLANT", "emberfall's ledger still reads through the node")
		})
	}
}
