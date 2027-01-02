package coding_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	arbor "github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tooltest"
	"github.com/loaapp/arbor/usecase"
)

// An agent's ws_import and ws_export on a workspace on a host, through the
// workspace actor, the module's place and the daemon's write and read: the
// session's blob goes into the host's tree and a file of the host's tree comes
// back as a blob of the session, each by reference, with no bytes in a reply.
func TestAnAgentImportsAndExportsOnAWorkspaceOnAHost(t *testing.T) {
	tooltest.Path(t, tooltest.Git)
	const text = "label,count\nalpha,1\nbeta,2\n"
	var (
		mu   sync.Mutex
		reqs []model.Request
		ref  string
	)
	clock := memory.NewClock(storetest.T0)
	prov := provision.NewMemory(clock)
	d := daemontest.New(t, daemontest.Config{Token: hostToken})
	prov.RouteTo(func(provision.HostRef) string { return d.URL() })
	hosts := arbor.WithCodingHosts(arbor.CodingHosts{
		Provisioners:      map[string]provision.Provisioner{provision.MemoryBackend: prov},
		ProvisionDeadline: time.Hour,
		HostToken: func(context.Context, string, int) (string, string, error) {
			return hostToken, tokenHash(hostToken), nil
		},
	})
	done := func(req model.Request, name string) bool {
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCall && it.Name == name {
				return true
			}
		}
		return false
	}
	n := arbortest.New(t, arbortest.WithArborOptions(hosts), arbortest.WithResponder(func(req model.Request) scripted.Reply {
		mu.Lock()
		defer mu.Unlock()
		reqs = append(reqs, req)
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !done(req, "ws_import"):
			return scripted.Calls(scripted.Call{Name: "ws_import", Args: map[string]any{"workspace": "repo", "ref": ref, "path": "data/in.csv"}})
		case !done(req, "ws_export"):
			return scripted.Calls(scripted.Call{Name: "ws_export", Args: map[string]any{"workspace": "repo", "path": "data/in.csv"}})
		}
		return scripted.Text("done")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(actorApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}}.
		WithSection(coding.Name, onTheMemoryBackend(t, `{"repo":{"app":{"url":"https://git.example.test/app.git"}}}`)))
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	art, err := n.App.Blobs.Artifacts.Put(context.Background(), ses.Session.ID, "text/csv", []byte(text), "person", clock.Now())
	require.NoError(t, err)
	mu.Lock()
	ref = art.Ref
	mu.Unlock()
	n.Say(ses.Session.ID, "fixer", "put the csv in the repo", cust)

	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool {
		for _, a := range r.Agents {
			if strings.Contains(a.DefinitionURN, ":workspace:") && strings.Contains(string(domain.ShownOf(a.Projection)["arbor.coding.workspace"]), `"waiting":1`) {
				return true
			}
		}
		return false
	})
	ctx := context.Background()
	require.NoError(t, n.App.Coding.Reconcile(ctx))
	d.Control().Advance()
	d.Control().Advance()
	n.Clock.Advance(10 * time.Second)
	require.NoError(t, n.App.Coding.Reconcile(ctx))
	n.WaitQuiet(ses.Session.ID)

	got, err := os.ReadFile(filepath.Join(d.Root(), "data", "in.csv"))
	require.NoError(t, err, "the host's tree holds the file")
	assert.Equal(t, text, string(got))

	outputs := map[string]string{}
	mu.Lock()
	defer mu.Unlock()
	for _, req := range reqs {
		calls := map[string]string{}
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCall {
				calls[it.CallID] = it.Name
			}
		}
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCallResult {
				outputs[calls[it.CallID]] = it.OutputText()
			}
		}
	}
	assert.Contains(t, outputs["ws_import"], "data/in.csv")
	assert.Contains(t, outputs["ws_import"], art.Ref)
	assert.NotContains(t, outputs["ws_import"], "alpha", "no bytes in a reply")
	assert.Contains(t, outputs["ws_export"], "exported data/in.csv as "+art.Ref, "the same bytes are the same blob")
	assert.NotContains(t, outputs["ws_export"], "alpha")
}
