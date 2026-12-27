// Package githubapptest is GitHub's REST endpoint for installation access
// tokens, in process, for tests of the github_app kind: it verifies the App's
// JWT as GitHub does (RS256 with the App's key, iss the App's id, iat not in
// the future and not far past, exp in the future and within ten minutes) and
// the requested repositories and permissions against what the installation
// covers, and answers a token that expires an hour after its own clock. It
// imports no package of ours.
package githubapptest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// TokenLife is how long a token the fake issues lives, as GitHub's does.
const TokenLife = time.Hour

// Request is what one accepted mint asked.
type Request struct {
	Installation string
	Repositories []string
	Permissions  map[string]string
	// JWT is the claims of the App's assertion, as the fake verified them.
	IssuedAt, ExpiresAt time.Time
	Issuer              string
	Token               string // the token answered
	Expires             time.Time
}

// Clock is the instant the fake's expiries and JWT checks use.
type Clock interface{ Now() time.Time }

// Fake is the endpoint.
type Fake struct {
	*httptest.Server
	AppID        string
	Installation string

	clock Clock
	key   *rsa.PrivateKey

	mu       sync.Mutex
	covers   map[string]bool
	reqs     []Request
	refusals int
	down     bool
	seq      int
	hold     chan struct{}
	started  chan struct{}
}

// New starts a fake for App appID and installation id, which covers repos
// (names without the owner).
func New(t *testing.T, clock Clock, appID, installation string, repos ...string) *Fake {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &Fake{AppID: appID, Installation: installation, clock: clock, key: key, covers: map[string]bool{}}
	for _, r := range repos {
		f.covers[r] = true
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Server.Close)
	return f
}

// PrivateKeyPEM is the App's private key as GitHub hands it out (PKCS#1).
func (f *Fake) PrivateKeyPEM() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(f.key)}))
}

// OtherKeyPEM is a key the App does not have: a JWT signed with it is a 401.
func OtherKeyPEM(t *testing.T) string {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}))
}

// Down makes the endpoint answer 503 (true), or work again.
func (f *Fake) Down(down bool) { f.mu.Lock(); f.down = down; f.mu.Unlock() }

// Requests are the accepted mints, in order.
func (f *Fake) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reqs)
}

// Refusals counts the requests answered with a refusal.
func (f *Fake) Refusals() int { f.mu.Lock(); defer f.mu.Unlock(); return f.refusals }

// Hold makes mints wait until release is called; started is closed when the
// first one has arrived.
func (f *Fake) Hold() (started <-chan struct{}, release func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hold, f.started = make(chan struct{}), make(chan struct{})
	h, s := f.hold, f.started
	var once sync.Once
	return s, func() { once.Do(func() { close(h) }) }
}

func (f *Fake) refuse(w http.ResponseWriter, code int, msg string) {
	f.mu.Lock()
	f.refusals++
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	down, hold, started := f.down, f.hold, f.started
	f.mu.Unlock()
	if hold != nil {
		select {
		case <-started:
		default:
			close(started)
		}
		<-hold
	}
	if down {
		f.refuse(w, http.StatusServiceUnavailable, "down")
		return
	}
	want := "/app/installations/" + f.Installation + "/access_tokens"
	if r.Method != http.MethodPost {
		f.refuse(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/app/installations/") {
		f.refuse(w, http.StatusNotFound, "Not Found")
		return
	}
	bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		f.refuse(w, http.StatusUnauthorized, "A JSON web token could not be decoded")
		return
	}
	now := f.clock.Now()
	claims := jwt.RegisteredClaims{}
	_, err := jwt.ParseWithClaims(bearer, &claims, func(*jwt.Token) (any, error) { return &f.key.PublicKey, nil },
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithTimeFunc(f.clock.Now), jwt.WithIssuedAt(), jwt.WithExpirationRequired(), jwt.WithLeeway(0))
	switch {
	case err != nil:
		f.refuse(w, http.StatusUnauthorized, "A JSON web token could not be decoded")
		return
	case claims.Issuer != f.AppID:
		f.refuse(w, http.StatusUnauthorized, "Issuer is not the App")
		return
	case claims.IssuedAt == nil || claims.ExpiresAt == nil:
		f.refuse(w, http.StatusUnauthorized, "iat and exp are required")
		return
	case claims.ExpiresAt.Sub(now) > 10*time.Minute:
		f.refuse(w, http.StatusUnauthorized, "'Expiration time' claim ('exp') must be a numeric value representing the future time at which the assertion expires and be no more than 10 minutes")
		return
	case now.Sub(claims.IssuedAt.Time) > 15*time.Minute:
		f.refuse(w, http.StatusUnauthorized, "'Issued at' claim ('iat') is too old")
		return
	}
	var body struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.refuse(w, http.StatusUnprocessableEntity, "Invalid request body")
		return
	}
	if r.URL.Path != want {
		f.refuse(w, http.StatusNotFound, "Not Found")
		return
	}
	for _, repo := range body.Repositories {
		if !f.covers[repo] {
			f.refuse(w, http.StatusUnprocessableEntity, "There is at least one repository that does not exist or is not accessible to the parent installation.")
			return
		}
	}
	for perm, level := range body.Permissions {
		if perm != "contents" || (level != "read" && level != "write") {
			f.refuse(w, http.StatusUnprocessableEntity, "The permissions requested are not granted to this installation.")
			return
		}
	}
	f.mu.Lock()
	f.seq++
	tok := fmt.Sprintf("ghs_fake%04d", f.seq)
	exp := now.Add(TokenLife)
	f.reqs = append(f.reqs, Request{Installation: f.Installation, Repositories: body.Repositories, Permissions: body.Permissions,
		IssuedAt: claims.IssuedAt.Time, ExpiresAt: claims.ExpiresAt.Time, Issuer: claims.Issuer, Token: tok, Expires: exp})
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"token": tok, "expires_at": exp.UTC().Format(time.RFC3339),
		"permissions": body.Permissions, "repository_selection": "selected"})
}
