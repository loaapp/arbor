package githubapp_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/credentials/credentialstest"
	"github.com/loaapp/arbor/credentials/githubapp"
	"github.com/loaapp/arbor/credentials/githubapp/githubapptest"
	"github.com/loaapp/arbor/domain"
)

type env struct {
	m      *githubapp.Minter
	fake   *githubapptest.Fake
	clock  *credentialstest.ManualClock
	logs   *bytes.Buffer
	recipe domain.ConnectionRecipe
	key    *string
}

type safeBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *safeBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func newEnv(t *testing.T) (*env, *safeBuf) {
	t.Helper()
	clock := credentialstest.NewManualClock()
	fake := githubapptest.New(t, clock, "12345", "678", "widgets", "gadgets")
	key := fake.PrivateKeyPEM()
	logs := &safeBuf{}
	rec := domain.ConnectionRecipe{Name: "ghapp", Kind: domain.RecipeGitHubApp, AppID: "12345", InstallationID: "678",
		PrivateKey: "secret:ghapp_key", APIURL: fake.URL}
	e := &env{fake: fake, clock: clock, recipe: rec, key: &key}
	e.m = githubapp.New(githubapp.Config{
		Recipes: func(_ context.Context, name string) (domain.ConnectionRecipe, error) {
			if name != e.recipe.Name {
				return domain.ConnectionRecipe{}, domain.RecipeNotFound(name)
			}
			return e.recipe, nil
		},
		Secrets: func(_ context.Context, _ domain.SecretContext, ref string) (string, error) {
			if ref != "secret:ghapp_key" {
				return "", errors.New("no such secret")
			}
			return *e.key, nil
		},
		HTTP:   fake.Client(),
		Clock:  clock,
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	t.Cleanup(e.m.Close)
	return e, logs
}

func req(repo string, a domain.GitAccess) domain.GitTokenRequest {
	return domain.GitTokenRequest{Connection: "ghapp", Context: domain.SecretContext{App: "support"}, Remote: "https://github.com/acme/" + repo + ".git", Access: a}
}

func TestMintIsNarrowedToTheRepositoryAndTheOperation(t *testing.T) {
	e, _ := newEnv(t)
	tok, err := e.m.GitToken(t.Context(), req("widgets", domain.GitRead))
	require.NoError(t, err)
	_, err = e.m.GitToken(t.Context(), req("widgets", domain.GitWrite))
	require.NoError(t, err)
	got := e.fake.Requests()
	require.Len(t, got, 2)
	assert.Equal(t, []string{"widgets"}, got[0].Repositories)
	assert.Equal(t, map[string]string{"contents": "read"}, got[0].Permissions)
	assert.Equal(t, map[string]string{"contents": "write"}, got[1].Permissions)
	assert.Equal(t, "12345", got[0].Issuer)
	assert.Equal(t, got[0].Token, tok.Value)
	assert.Equal(t, got[0].Expires, tok.ExpiresAt, "the token's expiry is GitHub's own")
	assert.WithinDuration(t, e.clock.Now(), got[0].IssuedAt, 2*time.Minute)
	assert.LessOrEqual(t, got[0].ExpiresAt.Sub(e.clock.Now()), 10*time.Minute)
}

func TestCachePerInstallationRepositoryAndPermissions(t *testing.T) {
	e, _ := newEnv(t)
	a, _ := e.m.GitToken(t.Context(), req("widgets", domain.GitRead))
	b, _ := e.m.GitToken(t.Context(), req("widgets", domain.GitRead))
	assert.Equal(t, a.Value, b.Value)
	assert.Len(t, e.fake.Requests(), 1)
	_, _ = e.m.GitToken(t.Context(), req("gadgets", domain.GitRead))
	_, _ = e.m.GitToken(t.Context(), req("widgets", domain.GitWrite))
	assert.Len(t, e.fake.Requests(), 3, "another repository and another permission set are each their own token")
}

func TestConcurrentCallersShareOneMint(t *testing.T) {
	e, _ := newEnv(t)
	started, release := e.fake.Hold()
	var wg sync.WaitGroup
	toks := make([]string, 8)
	for i := range toks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := e.m.GitToken(t.Context(), req("widgets", domain.GitWrite))
			if err == nil {
				toks[i] = tok.Value
			}
		}()
	}
	<-started
	release()
	wg.Wait()
	assert.Len(t, e.fake.Requests(), 1)
	for _, v := range toks {
		assert.Equal(t, toks[0], v)
		assert.NotEmpty(t, v)
	}
}

func TestRefreshesEarlyAndNeverServesPastItsOwnExpiry(t *testing.T) {
	e, _ := newEnv(t)
	first, err := e.m.GitToken(t.Context(), req("widgets", domain.GitWrite))
	require.NoError(t, err)
	// past two thirds of its hour: still served, and one refresh starts
	e.clock.Advance(45 * time.Minute)
	again, err := e.m.GitToken(t.Context(), req("widgets", domain.GitWrite))
	require.NoError(t, err)
	assert.Equal(t, first.Value, again.Value)
	assert.False(t, again.ExpiresAt.After(first.ExpiresAt), "a cached token goes out with its own expiry, never a later one")
	require.Eventually(t, func() bool { return len(e.fake.Requests()) == 2 }, 10*time.Second, 5*time.Millisecond, "the refresh ran before the token ended")
	require.Eventually(t, func() bool {
		tok, err := e.m.GitToken(t.Context(), req("widgets", domain.GitWrite))
		return err == nil && tok.Value != first.Value
	}, 10*time.Second, 5*time.Millisecond)
	// a failed refresh serves the token it has until its own expiry, never after
	e.fake.Down(true)
	e.clock.Advance(40 * time.Minute) // the second token is 40 minutes old
	third, err := e.m.GitToken(t.Context(), req("widgets", domain.GitWrite))
	require.NoError(t, err)
	assert.True(t, third.ExpiresAt.After(e.clock.Now()))
	e.clock.Advance(time.Hour)
	_, err = e.m.GitToken(t.Context(), req("widgets", domain.GitWrite))
	require.Error(t, err)
	assert.True(t, domain.IsRetryable(err))
}

func TestGitHubDownIsUnavailableAndRetryable(t *testing.T) {
	e, _ := newEnv(t)
	e.fake.Down(true)
	_, err := e.m.GitToken(t.Context(), req("widgets", domain.GitRead))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialSource), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	e.fake.Down(false)
	e.clock.Advance(time.Minute) // past the failure's backoff
	_, err = e.m.GitToken(t.Context(), req("widgets", domain.GitRead))
	require.NoError(t, err)
}

func TestABadKeyIsRefusedAndNotRetried(t *testing.T) {
	e, logs := newEnv(t)
	other := githubapptest.OtherKeyPEM(t)
	e.key = &other
	_, err := e.m.GitToken(t.Context(), req("widgets", domain.GitRead))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialRefused), "%v", err)
	assert.False(t, domain.IsRetryable(err))
	assert.NotContains(t, fmt.Sprint(err, logs.String()), "PRIVATE KEY")
}

func TestAnInstallationThatDoesNotCoverTheRepositoryIsRefused(t *testing.T) {
	e, _ := newEnv(t)
	_, err := e.m.GitToken(t.Context(), req("secrets", domain.GitRead))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialRefused), "%v", err)
	assert.False(t, domain.IsRetryable(err))
	de := domain.As(err)
	require.NotNil(t, de)
	require.NotEmpty(t, de.Details)
	assert.Equal(t, "repository", de.Details[0].Field)
}

func TestARecipeThatIsNotAGitHubAppOrIsMissingIsRefusedBeforeAnyRequest(t *testing.T) {
	e, _ := newEnv(t)
	r := req("widgets", domain.GitRead)
	r.Connection = "nope"
	_, err := e.m.GitToken(t.Context(), r)
	assert.True(t, domain.HasCode(err, domain.CodeRecipeNotFound), "%v", err)
	e.recipe = domain.ConnectionRecipe{Name: "ghapp", Kind: domain.RecipeOAuth2}
	_, err = e.m.GitToken(t.Context(), req("widgets", domain.GitRead))
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	e.recipe = domain.ConnectionRecipe{Name: "ghapp", Kind: domain.RecipeGitHubApp, AppID: "1", InstallationID: "2", PrivateKey: "secret:ghapp_key", APIURL: e.fake.URL}
	r = req("widgets", domain.GitRead)
	r.Remote = "/local/clone"
	_, err = e.m.GitToken(t.Context(), r)
	assert.True(t, domain.HasCode(err, domain.CodeGitTokenRepository), "%v", err)
	assert.Zero(t, e.fake.Refusals()+len(e.fake.Requests()), "nothing was sent")
}

func TestNoKeyOrTokenInErrorsOrLogs(t *testing.T) {
	e, logs := newEnv(t)
	tok, err := e.m.GitToken(t.Context(), req("widgets", domain.GitWrite))
	require.NoError(t, err)
	e.fake.Down(true)
	e.clock.Advance(2 * time.Hour)
	_, err = e.m.GitToken(t.Context(), req("widgets", domain.GitWrite))
	require.Error(t, err)
	out := fmt.Sprint(err, logs.String())
	assert.NotContains(t, out, tok.Value)
	assert.NotContains(t, out, "PRIVATE KEY")
	assert.NotContains(t, out, "eyJ", "no JWT")
}

func TestAMissingSecretIsRefused(t *testing.T) {
	e, _ := newEnv(t)
	e.recipe.PrivateKey = "secret:absent"
	_, err := e.m.GitToken(t.Context(), req("widgets", domain.GitRead))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialRefused), "%v", err)
}
