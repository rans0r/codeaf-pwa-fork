package serve

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/api"
)

// bitbucketAt sends every request to server, whatever host it names, the way
// the Bitbucket connection's signed client reaches Bitbucket.
type bitbucketAt struct{ server *url.URL }

func (s bitbucketAt) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = s.server.Scheme, s.server.Host
	return http.DefaultTransport.RoundTrip(r)
}

// setupBitbucket connects a fake Bitbucket holding acme/api and acme/web, and
// no GitHub at all.
func setupBitbucket(t *testing.T, f *peopleV2Fixture) {
	t.Helper()
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	f.h.config.ProfileDir = t.TempDir()
	mux := http.NewServeMux()
	answer := func(path string, v any) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		})
	}
	answer("/2.0/user", map[string]any{"nickname": "dev", "display_name": "Dev Person"})
	answer("/2.0/user/workspaces", map[string]any{"values": []any{map[string]any{"workspace": map[string]any{"slug": "acme"}}}})
	answer("/2.0/repositories/acme", map[string]any{"values": []any{
		map[string]any{"full_name": "acme/api", "size": 3 << 20, "is_private": true},
		map[string]any{"full_name": "acme/web", "size": 1024},
	}})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	address, _ := url.Parse(server.URL)
	f.h.config.Bitbucket = func(context.Context) *http.Client { return &http.Client{Transport: bitbucketAt{address}} }
}

// SETUP NEEDS NO GITHUB WHEN BITBUCKET IS CONNECTED. Its repositories are the
// ones a person picks; the step the desktop calls GitHub is passed by the
// Bitbucket account; no issue is read from GitHub for them; a checkout whose
// origin is on Bitbucket is accepted; and each one is watched as Bitbucket's.
func TestSetupWithOnlyBitbucketWatchesItsRepositories(t *testing.T) {
	f := peopleV2Setup(t, api.FactorySolo)
	setupBitbucket(t, f)

	var out api.FactorySetup
	f.request(t, "GET", "/v1/factory-setup/local", "operator-secret", nil, 200, &out)
	if out.State != "repos" || !out.GitHub.Connected || out.GitHub.Handle != "dev" || out.GitHub.Error != nil {
		t.Fatalf("setup with Bitbucket alone: state %q connected %v handle %q error %v", out.State, out.GitHub.Connected, out.GitHub.Handle, out.GitHub.Error)
	}
	if len(out.Repos) != 2 || out.Repos[0].ID != "acme/api" || out.Repos[0].Forge != factory.ForgeBitbucket || out.Repos[0].CloneMB != 3 || !out.Repos[0].OpenIssuesExact {
		t.Fatalf("repositories offered: %+v", out.Repos)
	}

	f.request(t, "POST", "/v1/factory-setup/local", "operator-secret", api.FactorySetupRequest{Verb: "select_repos", RepoIDs: []string{"acme/api"}}, 200, &out)
	deadline := time.Now().Add(10 * time.Second)
	for out.State == "reading" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		f.request(t, "GET", "/v1/factory-setup/local", "operator-secret", nil, 200, &out)
	}
	if out.State != "checkouts" {
		t.Fatalf("after choosing acme/api setup is %q, want checkouts", out.State)
	}
	if out.Repos[0].Read != "empty" {
		t.Fatalf("acme/api read as %q, want empty: its issues are not GitHub's to read", out.Repos[0].Read)
	}
	if repos, _ := f.st.Repos(); len(repos) != 1 || repos[0] != "acme/api" {
		t.Fatalf("watched %v, want acme/api", repos)
	}
	if got := f.st.RepoForge("acme/api"); got != factory.ForgeBitbucket {
		t.Fatalf("acme/api is watched on %q, want bitbucket", got)
	}
	if github, _ := f.st.GitHubRepos(); len(github) != 0 {
		t.Fatalf("the GitHub poll would ask GitHub about %v", github)
	}

	dir := filepath.Join(t.TempDir(), "api")
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "remote", "add", "origin", "git@bitbucket.org:acme/api.git"}} {
		if raw, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, raw)
		}
	}
	f.request(t, "POST", "/v1/factory-setup/local", "operator-secret", api.FactorySetupRequest{Verb: "checkout", RepoID: "acme/api", Path: dir}, 200, &out)
	if out.Repos[0].Clone != "found" || f.st.CheckoutDir("acme/api") != dir {
		t.Fatalf("checkout: clone %q, kept %q", out.Repos[0].Clone, f.st.CheckoutDir("acme/api"))
	}
	f.request(t, "POST", "/v1/factory-setup/local", "operator-secret", api.FactorySetupRequest{Verb: "done"}, 200, &out)
	if out.State != "done" {
		t.Fatalf("setup ended %q, want done", out.State)
	}
	// A finished setup with no GitHub stays finished.
	f.request(t, "GET", "/v1/factory-setup/local", "operator-secret", nil, 200, &out)
	if out.State != "done" {
		t.Fatalf("reopened setup is %q, want done", out.State)
	}
}

// A CHECKOUT OF ANOTHER REPOSITORY IS REFUSED for a Bitbucket repository, as
// it is for a GitHub one.
func TestABitbucketCheckoutMustNameItsRepository(t *testing.T) {
	f := peopleV2Setup(t, api.FactorySolo)
	setupBitbucket(t, f)
	var out api.FactorySetup
	f.request(t, "GET", "/v1/factory-setup/local", "operator-secret", nil, 200, &out)
	f.request(t, "POST", "/v1/factory-setup/local", "operator-secret", api.FactorySetupRequest{Verb: "select_repos", RepoIDs: []string{"acme/api"}}, 200, &out)
	deadline := time.Now().Add(10 * time.Second)
	for out.State == "reading" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		f.request(t, "GET", "/v1/factory-setup/local", "operator-secret", nil, 200, &out)
	}
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "remote", "add", "origin", "https://bitbucket.org/acme/web.git"}} {
		if raw, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, raw)
		}
	}
	f.request(t, "POST", "/v1/factory-setup/local", "operator-secret", api.FactorySetupRequest{Verb: "checkout", RepoID: "acme/api", Path: dir}, 409, nil)
}

// THE REPOSITORIES PAGE OFFERS BITBUCKET'S TOO, and one turned on there is
// watched as Bitbucket's before anything can poll it.
func TestTheRepositoriesPageOffersAndWatchesBitbucketRepositories(t *testing.T) {
	f := peopleV2Setup(t, api.FactorySolo)
	setupBitbucket(t, f)
	f.h.seam.Repos = func(context.Context) ([]string, []factory.RepoInfo, error) {
		watched, err := f.st.Repos()
		return watched, nil, err
	}
	var page struct {
		Watched   []string     `json:"watched"`
		Available []Repository `json:"available"`
	}
	f.request(t, "GET", "/v1/repos", "operator-secret", nil, 200, &page)
	if len(page.Available) != 2 || page.Available[0].Full != "acme/api" || page.Available[0].Owner != "acme" || page.Available[0].Name != "api" || !page.Available[0].Private {
		t.Fatalf("offered %+v, want acme/api and acme/web", page.Available)
	}
	f.request(t, "PUT", "/v1/repos", "operator-secret", map[string]any{"watched": []string{"acme/web"}}, 200, nil)
	if got := f.st.RepoForge("acme/web"); got != factory.ForgeBitbucket {
		t.Fatalf("acme/web turned on from the page is on %q, want bitbucket", got)
	}
	if github, _ := f.st.GitHubRepos(); len(github) != 0 {
		t.Fatalf("the GitHub poll would ask GitHub about %v", github)
	}
	// Turning one repository on by itself marks it Bitbucket's too.
	f.request(t, "PUT", "/v1/repos/acme/api", "operator-secret", map[string]any{"on": true}, 200, nil)
	if got := f.st.RepoForge("acme/api"); got != factory.ForgeBitbucket {
		t.Fatalf("acme/api turned on by itself is on %q, want bitbucket", got)
	}
	if github, _ := f.st.GitHubRepos(); len(github) != 0 {
		t.Fatalf("the GitHub poll would ask GitHub about %v", github)
	}
}

// BACK FROM REPOSITORIES STAYS ON THE GITHUB STEP. With Bitbucket filling the
// step, every look at setup used to move it straight on to Repositories, so a
// person who also wanted GitHub could never connect it. Back now holds the
// step until they continue or connect GitHub there.
func TestBackFromBitbucketsRepositoriesLetsGitHubBeConnected(t *testing.T) {
	f := peopleV2Setup(t, api.FactorySolo)
	setupBitbucket(t, f)
	asked := false
	f.h.seam.ConnectGitHub = func(context.Context, string) error { asked = true; return errors.New("not in this test") }
	var out api.FactorySetup
	f.request(t, "GET", "/v1/factory-setup/local", "operator-secret", nil, 200, &out)
	if out.State != "repos" {
		t.Fatalf("setup with Bitbucket alone is %q, want repos", out.State)
	}
	f.request(t, "POST", "/v1/factory-setup/local", "operator-secret", api.FactorySetupRequest{Verb: "back"}, 200, &out)
	f.request(t, "GET", "/v1/factory-setup/local", "operator-secret", nil, 200, &out)
	if out.State != "github" {
		t.Fatalf("after Back setup is %q, want it to stay on the GitHub step", out.State)
	}
	f.request(t, "POST", "/v1/factory-setup/local", "operator-secret", api.FactorySetupRequest{Verb: "connect", Source: "gh"}, 409, nil)
	if !asked {
		t.Fatal("connecting GitHub from the GitHub step was refused before GitHub was asked")
	}
	f.request(t, "POST", "/v1/factory-setup/local", "operator-secret", api.FactorySetupRequest{Verb: "discover"}, 200, &out)
	if out.State != "repos" {
		t.Fatalf("continuing from the GitHub step left setup %q, want repos", out.State)
	}
}
