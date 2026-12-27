package domain_test

import (
	"fmt"
	"testing"

	"github.com/loaapp/arbor/domain"
)

func TestRepositoryOf(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/acme/widgets.git":    "acme/widgets",
		"https://github.com/acme/widgets":        "acme/widgets",
		"https://x-access-token@github.com/a/b/": "a/b",
		"git@github.com:acme/widgets.git":        "acme/widgets",
		"ssh://git@github.com/acme/widgets.git":  "acme/widgets",
		"https://github.com/acme":                "",
		"https://github.com/acme/widgets/extra":  "",
		"/local/path/repo":                       "",
		"":                                       "",
	} {
		if got := domain.RepositoryOf(in); got != want {
			t.Errorf("RepositoryOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGitTokenRequestPrintsNoUserInfo(t *testing.T) {
	r := domain.GitTokenRequest{Connection: "gh", Remote: "https://user:hunter2@github.com/a/b.git", Access: domain.GitWrite}
	if s := fmt.Sprintf("%v %+v %s", r, r, r); containsAny(s, "hunter2") {
		t.Fatalf("request printed its remote's user info: %s", s)
	}
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		for i := 0; i+len(x) <= len(s); i++ {
			if s[i:i+len(x)] == x {
				return true
			}
		}
	}
	return false
}

func TestGitHubAppRecipeValidates(t *testing.T) {
	ok := domain.ConnectionRecipe{Name: "ghapp", Kind: domain.RecipeGitHubApp, AppID: "12345", InstallationID: "678", PrivateKey: "secret:ghapp_key"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	if !ok.Complete() {
		t.Fatal("a recipe with its three fields is complete")
	}
	for name, mut := range map[string]func(*domain.ConnectionRecipe){
		"literal key":       func(r *domain.ConnectionRecipe) { r.PrivateKey = "-----BEGIN RSA PRIVATE KEY-----" },
		"no key":            func(r *domain.ConnectionRecipe) { r.PrivateKey = "" },
		"bad installation":  func(r *domain.ConnectionRecipe) { r.InstallationID = "abc" },
		"no app":            func(r *domain.ConnectionRecipe) { r.AppID = "" },
		"bad api url":       func(r *domain.ConnectionRecipe) { r.APIURL = "ftp://x" },
		"oauth client left": func(r *domain.ConnectionRecipe) { r.ClientID = "x" },
	} {
		r := ok
		mut(&r)
		if err := r.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
