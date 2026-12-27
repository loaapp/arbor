package coding

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time { return c.t }

type recordedTokens struct {
	reqs []domain.GitTokenRequest
	tok  domain.AccessToken
	err  error
}

func (r *recordedTokens) GitToken(_ context.Context, req domain.GitTokenRequest) (domain.AccessToken, error) {
	r.reqs = append(r.reqs, req)
	return r.tok, r.err
}

func connectionWorld(t *testing.T, push string) (*Module, *recordedTokens, *fakeClock, Workspace) {
	t.Helper()
	clock := &fakeClock{t: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)}
	tokens := &recordedTokens{tok: domain.AccessToken{Value: "ghs_tok", ExpiresAt: clock.t.Add(37 * time.Minute)}}
	m := &Module{d: Deps{Clock: clock, GitTokens: tokens}}
	w := Workspace{Actor: "ws1", App: "fixer", Partition: "acme", Remote: "https://github.com/acme/widgets.git",
		Policy: mustJSON(Policy{Repo: Repo{URL: "https://github.com/acme/widgets.git", Connection: "ghapp", Push: push}})}
	return m, tokens, clock, w
}

// The credential a host is told is the minted token's own, and its end is
// the token's own end: never the fixed life a stored secret is given.
func TestAConnectionsCredentialEndsWhenItsTokenDoes(t *testing.T) {
	m, tokens, clock, w := connectionWorld(t, "")
	p := PolicyOf(w)
	c, err := m.credential(context.Background(), w, p, domain.GitRead)
	require.NoError(t, err)
	assert.Equal(t, "ghs_tok", c.Secret)
	assert.Equal(t, clock.t.Add(37*time.Minute), m.credentialEnd(c.Expires))
	// a cached token handed out later still ends where it ended
	clock.t = clock.t.Add(30 * time.Minute)
	c, err = m.credential(context.Background(), w, p, domain.GitWrite)
	require.NoError(t, err)
	assert.Equal(t, tokens.tok.ExpiresAt, m.credentialEnd(c.Expires), "never past the token's own expiry")
	assert.False(t, m.credentialEnd(c.Expires).After(tokens.tok.ExpiresAt))
	// a stored secret has no end of its own: the declared life from now
	assert.Equal(t, clock.t.Add(credentialLife), m.credentialEnd(time.Time{}))
}

func TestAConnectionIsAskedForThisRepositoryAndTheOperation(t *testing.T) {
	m, tokens, _, w := connectionWorld(t, "")
	p := PolicyOf(w)
	_, _ = m.credential(context.Background(), w, p, domain.GitRead)
	_, _ = m.credential(context.Background(), w, p, domain.GitWrite)
	require.Len(t, tokens.reqs, 2)
	assert.Equal(t, domain.GitRead, tokens.reqs[0].Access)
	assert.Equal(t, domain.GitWrite, tokens.reqs[1].Access)
	for _, r := range tokens.reqs {
		assert.Equal(t, "ghapp", r.Connection)
		assert.Equal(t, w.Remote, r.Remote)
		assert.Equal(t, domain.SecretContext{App: "fixer", Partition: "acme"}, r.Context, "the app's or partition's, never a participant's")
	}
}

// The local engine takes one credential for its fetches and its push through
// its Secrets: write where the policy lets it push, read where it does not.
func TestTheLocalEnginesConnectionTokenFollowsThePushRule(t *testing.T) {
	for push, want := range map[string]domain.GitAccess{"": domain.GitWrite, PushBranch: domain.GitWrite, PushNone: domain.GitRead} {
		m, tokens, _, w := connectionWorld(t, push)
		v, err := m.engineSecret(w)(context.Background(), PolicyOf(w).Repo.AuthRef())
		require.NoError(t, err)
		assert.Equal(t, "ghs_tok", v)
		require.Len(t, tokens.reqs, 1)
		assert.Equal(t, want, tokens.reqs[0].Access, "push=%q", push)
	}
}

func TestAConnectionThatCannotMintIsACredentialRefusalWithoutTheTokenOrKey(t *testing.T) {
	m, tokens, _, w := connectionWorld(t, "")
	tokens.err = domain.New(domain.CodeCredentialSource, "GitHub is not answering now").WithRetryable(true)
	_, err := m.credential(context.Background(), w, PolicyOf(w), domain.GitRead)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, CodeCredential))
	assert.True(t, domain.IsRetryable(err), "GitHub down is retryable")
	tokens.err = errors.New("x")
	_, err = m.credential(context.Background(), w, PolicyOf(w), domain.GitRead)
	assert.False(t, domain.IsRetryable(err))
	m.d.GitTokens = nil
	_, err = m.credential(context.Background(), w, PolicyOf(w), domain.GitRead)
	assert.True(t, domain.HasCode(err, CodeCredential), "a node that mints none refuses it")
}

func TestARepositoryWithAConnectionIsCredentialed(t *testing.T) {
	assert.True(t, Repo{Connection: "ghapp"}.HasAuth())
	assert.True(t, Repo{Auth: "secret:x"}.HasAuth())
	assert.False(t, Repo{}.HasAuth())
	assert.Equal(t, "connection:ghapp", Repo{Connection: "ghapp"}.AuthRef())
	assert.Equal(t, "secret:x", Repo{Auth: "secret:x"}.AuthRef())
	assert.Equal(t, "connection:ghapp", (Policy{Repo: Repo{Connection: "ghapp"}}).Engine().Auth)
	// the same unconfined refusal as a stored secret
	assert.Error(t, unconfined(Policy{Sandbox: SandboxNone, Repo: Repo{Connection: "ghapp"}}))
}

func TestAuthAndConnectionTogetherAreRefused(t *testing.T) {
	c := &Config{Repos: map[string]Repo{"app": {URL: "https://github.com/a/b.git", Auth: "secret:x", Connection: "ghapp"}}}
	var found bool
	for _, d := range c.SettingsDetails() {
		found = found || d.Field == "repo.app.connection"
	}
	assert.True(t, found)
	c = &Config{Sandbox: SandboxNone, Repos: map[string]Repo{"app": {URL: "https://github.com/a/b.git", Connection: "ghapp"}}}
	assert.NotEmpty(t, c.SettingsDetails(), "a connection under no sandbox is refused as an auth is")
}
