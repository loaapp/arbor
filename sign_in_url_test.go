package arbor_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
)

// signInOf boots a node on cfg and options and returns auth.sign_in from
// GET /v1/capabilities (nil when the node publishes none).
func signInOf(t *testing.T, cfg arbor.Config, opts ...arbor.Option) (map[string]any, error) {
	t.Helper()
	cfg.InMemory, cfg.NodeID, cfg.Behavior, cfg.Secret = true, "n", "echo", "s"
	a, err := arbor.New(context.Background(), cfg, opts...)
	if a != nil {
		t.Cleanup(func() { _ = a.Stores.Close(context.Background()) })
	}
	if err != nil {
		return nil, err
	}
	srv := httptest.NewServer(a.Handler)
	defer srv.Close()
	status, body := call(t, http.MethodGet, srv.URL+"/v1/capabilities", "", "")
	require.Equal(t, http.StatusOK, status, body)
	s, _ := body["auth"].(map[string]any)["sign_in"].(map[string]any)
	return s, nil
}

// A deployment whose sign-in is an authenticator of its own names the page
// without an OIDC issuer: Config.SignInURL (--sign-in-url) or
// arbor.WithSignInURL, published as auth.sign_in.url.
func TestASignInPageNamedWithoutAnIssuerIsPublished(t *testing.T) {
	const page = "https://login.example.test/sign-in"
	own := auth.NewStatic(map[string]domain.Identity{"t": {Subject: "ana", Audience: "player"}})

	s, err := signInOf(t, arbor.Config{Auth: "none", SignInURL: page}, arbor.WithAuthenticator(own))
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"url": page}, s, "the flag")

	s, err = signInOf(t, arbor.Config{Auth: "none"}, arbor.WithAuthenticator(own), arbor.WithSignInURL(page))
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"url": page}, s, "the option")

	s, err = signInOf(t, arbor.Config{Auth: "none", SignInURL: page}, arbor.WithSignInURL(page))
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"url": page}, s, "the same page from both")

	s, err = signInOf(t, arbor.Config{Auth: "none"}, arbor.WithAuthenticator(own))
	require.NoError(t, err)
	assert.Nil(t, s, "no page named, none published")
}

// The page is checked as the issuer file's sign_in is: an absolute https
// URL (http only to a loopback host) with no fragment; the boot refuses
// req.invalid naming the field.
func TestTheBootRefusesABadSignInURL(t *testing.T) {
	for _, tc := range []struct{ name, url string }{
		{"not a URL", "login.example.test/sign-in"},
		{"relative", "/login"},
		{"over http", "http://login.example.test/sign-in"},
		{"another scheme", "ftp://login.example.test/sign-in"},
		{"with a fragment", "https://login.example.test/sign-in#top"},
		{"with an empty fragment", "https://login.example.test/sign-in#"},
	} {
		t.Run(tc.name+" (flag)", func(t *testing.T) {
			_, err := signInOf(t, arbor.Config{Auth: "none", SignInURL: tc.url})
			requireSignInRefused(t, err)
		})
		t.Run(tc.name+" (option)", func(t *testing.T) {
			_, err := signInOf(t, arbor.Config{Auth: "none"}, arbor.WithSignInURL(tc.url))
			requireSignInRefused(t, err)
		})
	}
	s, err := signInOf(t, arbor.Config{Auth: "none", SignInURL: "http://127.0.0.1:8080/login"})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"url": "http://127.0.0.1:8080/login"}, s, "http to a loopback host")
}

func requireSignInRefused(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "req.invalid: %v", err)
	var fields []string
	for _, d := range domain.As(err).Details {
		fields = append(fields, d.Field)
	}
	assert.Contains(t, fields, "sign_in_url", "%v", err)
}

// A flag and an option naming different pages, or a page named beside an
// issuer file that names its own sign_in, are refused at boot, req.invalid
// naming both sources: two pages would leave the console to guess.
func TestTwoSignInPagesAreRefused(t *testing.T) {
	_, err := signInOf(t, arbor.Config{Auth: "none", SignInURL: "https://a.example.test/in"}, arbor.WithSignInURL("https://b.example.test/in"))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	assert.Contains(t, domain.As(err).Reason, "--sign-in-url")
	assert.Contains(t, domain.As(err).Reason, "WithSignInURL")

	iss := arbortest.ServeIssuer(t, issuerBody)
	file := iss.File
	_, err = signInOf(t, arbor.Config{IdentityIssuer: file, HTTPAllow: []string{iss.Host}, SignInURL: "https://login.example.test/sign-in"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	assert.Contains(t, domain.As(err).Reason, "--sign-in-url")
	assert.Contains(t, domain.As(err).Reason, "sign_in")

	// an issuer file with no sign_in of its own takes the named page
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	lines := ""
	for _, l := range splitLines(string(raw)) {
		if len(l) >= 8 && l[:8] == "sign_in:" {
			continue
		}
		lines += l + "\n"
	}
	bare := filepath.Join(t.TempDir(), "issuer.yaml")
	require.NoError(t, os.WriteFile(bare, []byte(lines), 0o600))
	s, err := signInOf(t, arbor.Config{IdentityIssuer: bare, HTTPAllow: []string{iss.Host}, SignInURL: "https://login.example.test/sign-in"})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"url": "https://login.example.test/sign-in"}, s)
}

func splitLines(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == '\n' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
