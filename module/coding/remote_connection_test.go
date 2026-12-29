package coding_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
)

type mintingTokens struct {
	mu    sync.Mutex
	reqs  []domain.GitTokenRequest
	life  time.Duration
	clock domain.Clock
}

func (m *mintingTokens) GitToken(_ context.Context, r domain.GitTokenRequest) (domain.AccessToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reqs = append(m.reqs, r)
	return domain.AccessToken{Value: daemontest.MadeUpGitToken, ExpiresAt: m.clock.Now().Add(m.life)}, nil
}

func (m *mintingTokens) seen() []domain.GitTokenRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]domain.GitTokenRequest(nil), m.reqs...)
}

// A workspace on a host whose repository names a github_app connection opens
// with a read token and saves with a write token, each minted on the node for
// the workspace's own repository, and the token is in no reply, log or row.
func TestAHostWorkspaceOnAConnectionIsOpenedAndSavedWithMintedTokens(t *testing.T) {
	h := newHostsOf(t, daemontest.Config{})
	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Connection: "ghapp"}
	tokens := &mintingTokens{life: 25 * time.Minute, clock: h.clock}
	d := h.deps("node-a")
	d.GitTokens = tokens
	m, err := coding.New(d)
	require.NoError(t, err)
	m.OpenOn(provision.MemoryBackend)
	h.nodes["node-a"] = m
	h.up(m, "p.w1")
	_, err = h.callAs(m, "p.w1", "w1", "write", map[string]any{"path": "work.txt", "content": "work\n"})
	require.NoError(t, err)

	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	saved, _ := r.flag(t, "saved")
	assert.True(t, saved)

	reqs := tokens.seen()
	require.NotEmpty(t, reqs)
	assert.Equal(t, domain.GitRead, reqs[0].Access, "the open's setup fetches")
	assert.Equal(t, domain.GitWrite, reqs[len(reqs)-1].Access, "the save pushes")
	for _, q := range reqs {
		assert.Equal(t, "ghapp", q.Connection)
		assert.Equal(t, h.row("p.w1").Remote, q.Remote)
	}
	for what, where := range map[string]string{"the reply": fmt.Sprint(r), "the logs": h.logs.String(), "the row": fmt.Sprintf("%+v", h.row("p.w1"))} {
		assert.NotContains(t, where, daemontest.MadeUpGitToken, what)
	}
}
