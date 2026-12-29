package main

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
	factorybitbucket "github.com/Agent-Field/codeaf/internal/factory/bitbucket"
	factoryrun "github.com/Agent-Field/codeaf/internal/factory/run"
	"github.com/Agent-Field/codeaf/internal/factory/store"
)

// bitbucketFloor is a floor watching team/api on Bitbucket and acme/web on
// GitHub.
func bitbucketFloor(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetRepos([]string{"team/api", "acme/web"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRepoForges(map[string]string{"team/api": factory.ForgeBitbucket}); err != nil {
		t.Fatal(err)
	}
	return st
}

// A REPOSITORY WATCHED AS BITBUCKET'S PUBLISHES THERE, exactly as a folder
// whose origin is there: the person's own git pushes, the connection opens
// the pull request, and GitHub is never asked who the person is.
func TestABitbucketRepositoryJobPublishesToBitbucket(t *testing.T) {
	st := bitbucketFloor(t)
	profile := t.TempDir()
	old := factoryBitbucketClient
	factoryBitbucketClient = func(context.Context, string) *http.Client { return &http.Client{} }
	t.Cleanup(func() { factoryBitbucketClient = old })

	publish := factoryPublisherOn(st, profile, noGitHub(t))
	target, err := publish(context.Background(), factory.Item{Repo: "team/api", Assignee: "sam"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := target.Source.(*factorybitbucket.Source); !ok {
		t.Fatalf("source = %T, want the Bitbucket source", target.Source)
	}
	if git, ok := target.Git.(factoryrun.ExecGit); !ok || git.Token != nil || git.Door != nil {
		t.Fatalf("git = %+v, want the person's own git", target.Git)
	}
	// An older job naming owner and repository apart is the same repository.
	if target, err := publish(context.Background(), factory.Item{Product: "team", Repo: "api"}); err != nil {
		t.Fatal(err)
	} else if _, ok := target.Source.(*factorybitbucket.Source); !ok {
		t.Fatalf("an older job's source = %T", target.Source)
	}
	// The post stage writes through Bitbucket too, and GitHub's repositories
	// keep GitHub's source.
	if src := factorySource(st, profile)("team/api"); src == nil || src.Name() != "bitbucket" {
		t.Fatalf("team/api's post stage writes through %v", src)
	}
}

// A BITBUCKET REPOSITORY NEEDS NO GITHUB TO BE CLONED: the checkout door says
// it will clone it with no GitHub token, and the clone door clones it with the
// person's own git.
func TestABitbucketRepositoryIsClonedWithThePersonsOwnGit(t *testing.T) {
	st := bitbucketFloor(t)
	door := factoryCheckoutDoor(st, st.CheckoutDir, func(context.Context) string { return "" })
	if state, err := door(context.Background(), "team/api"); state != factory.CheckoutWillClone || err != nil {
		t.Fatalf("team/api checkout = %q %v, want will_clone with no GitHub", state, err)
	}
	if state, _ := door(context.Background(), "acme/web"); state != factory.CheckoutMissing {
		t.Fatalf("acme/web with no GitHub token = %q, want missing", state)
	}

	// The clone goes to a local stand-in for bitbucket.org, through the
	// person's own git configuration.
	upstream := filepath.Join(t.TempDir(), "api.git")
	work := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "--bare", upstream},
		{"-C", work, "init", "-q"},
		{"-C", work, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "one"},
		{"-C", work, "push", "-q", upstream, "HEAD:refs/heads/main"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[url \""+upstream+"\"]\n\tinsteadOf = https://bitbucket.org/team/api.git\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := factoryCloneDoor(st, func(context.Context) string { t.Fatal("a Bitbucket clone asked for a GitHub token"); return "" })(context.Background(), "team/api")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil || st.CheckoutDir("team/api") != dir {
		t.Fatalf("clone at %q (kept %q): %v", dir, st.CheckoutDir("team/api"), err)
	}
}
