package store

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
)

// A REPOSITORY KNOWS ITS HOST. A watched repository on Bitbucket is recorded
// as such beside the list, survives the list being written again, and is left
// out of what the GitHub poll asks GitHub about.
func TestAWatchedRepositoryKeepsItsHost(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := st.RepoForge("acme/web"); got != factory.ForgeGitHub {
		t.Fatalf("an unrecorded repository is on %q, want github", got)
	}
	if err := st.SetRepos([]string{"acme/web", "team/api"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRepoForges(map[string]string{"Team/API": factory.ForgeBitbucket}); err != nil {
		t.Fatal(err)
	}
	if got := st.RepoForge("team/api"); got != factory.ForgeBitbucket {
		t.Fatalf("team/api is on %q, want bitbucket", got)
	}
	// Writing the list again keeps every host.
	if err := st.SetRepos([]string{"acme/web", "team/api", "acme/docs"}); err != nil {
		t.Fatal(err)
	}
	if got := st.RepoForge("team/api"); got != factory.ForgeBitbucket {
		t.Fatalf("after the list was written again team/api is on %q", got)
	}
	github, err := st.GitHubRepos()
	if err != nil || len(github) != 2 || github[0] != "acme/docs" || github[1] != "acme/web" {
		t.Fatalf("the GitHub poll asks about %v, %v; want acme/docs and acme/web", github, err)
	}
	// Recording GitHub forgets the mark.
	if err := st.SetRepoForges(map[string]string{"team/api": factory.ForgeGitHub}); err != nil {
		t.Fatal(err)
	}
	if got := st.RepoForge("team/api"); got != factory.ForgeGitHub {
		t.Fatalf("team/api is still on %q", got)
	}
	if err := st.SetRepoForges(map[string]string{"not a repo": factory.ForgeBitbucket}); err == nil {
		t.Fatal("a host was kept for something that is not owner/name")
	}
	if err := st.SetRepoForges(map[string]string{"acme/web": "gitlab"}); err == nil {
		t.Fatal("a host the factory does not know was kept")
	}
}

// A JOB IS ON BITBUCKET when its folder's origin is, or when its repository is
// watched as a Bitbucket one; any other job is GitHub's.
func TestAJobIsOnBitbucketByItsFolderOrItsRepository(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetRepos([]string{"team/api", "acme/web"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRepoForges(map[string]string{"team/api": factory.ForgeBitbucket}); err != nil {
		t.Fatal(err)
	}
	if !st.OnBitbucket(factory.Item{Repo: "team/api"}) {
		t.Error("a job on a Bitbucket repository is not on Bitbucket")
	}
	if !st.OnBitbucket(factory.Item{Product: "team", Repo: "api"}) {
		t.Error("an older job naming owner and repository apart is not on Bitbucket")
	}
	if st.OnBitbucket(factory.Item{Repo: "acme/web"}) {
		t.Error("a job on a GitHub repository is on Bitbucket")
	}
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "git@bitbucket.org:team/site.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if !st.OnBitbucket(factory.Item{Repo: dir}) {
		t.Error("a folder job whose origin is on Bitbucket is not on Bitbucket")
	}
}

// A CHECKOUT KEPT UNDER A SHORT NAME IS FOUND BY ITS BITBUCKET ORIGIN, as one
// kept for a GitHub repository is found by its GitHub origin.
func TestACheckoutIsFoundByItsBitbucketOrigin(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "api")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://bitbucket.org/team/api.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := st.SetCheckout("api", dir); err != nil {
		t.Fatal(err)
	}
	if got := st.CheckoutDir("team/api"); got != dir {
		t.Fatalf("team/api's checkout = %q, want %q", got, dir)
	}
}
