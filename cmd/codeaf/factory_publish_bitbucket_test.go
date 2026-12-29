package main

import (
	"context"
	"os/exec"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
	factorybitbucket "github.com/Agent-Field/codeaf/internal/factory/bitbucket"
	factorygithub "github.com/Agent-Field/codeaf/internal/factory/github"
	factoryrun "github.com/Agent-Field/codeaf/internal/factory/run"
	"net/http"
)

func bitbucketCheckout(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "git@bitbucket.org:acme/widget.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

func noGitHub(t *testing.T) func(string) factorygithub.API {
	return func(string) factorygithub.API {
		t.Fatal("a Bitbucket folder job asked for a GitHub client")
		return nil
	}
}

// A FOLDER ON BITBUCKET PUBLISHES THROUGH BITBUCKET, with the account
// connected here opening the pull request, and never asks GitHub who the
// job's person is. THE PUSH IS THE PERSON'S OWN GIT: their ssh key or
// credential helper, exactly as a push from their terminal, never the token.
func TestAFolderOnBitbucketPublishesWithTheBitbucketConnection(t *testing.T) {
	profile := t.TempDir()
	old := factoryBitbucketClient
	factoryBitbucketClient = func(_ context.Context, dir string) *http.Client {
		if dir != profile {
			t.Fatalf("read the connector of %q", dir)
		}
		return &http.Client{}
	}
	t.Cleanup(func() { factoryBitbucketClient = old })
	target, err := factoryPublisherWith(profile, noGitHub(t))(context.Background(), factory.Item{Repo: bitbucketCheckout(t), Assignee: "sam"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := target.Source.(*factorybitbucket.Source); !ok {
		t.Fatalf("source = %T, want the Bitbucket source", target.Source)
	}
	if git, ok := target.Git.(factoryrun.ExecGit); !ok || git.Token != nil || git.Door != nil {
		t.Fatalf("git = %+v, want the person's own git with no token", target.Git)
	}
}

// WITH NO BITBUCKET CONNECTION THE PUSH IS THE PUBLISH: the person's own git
// pushes the branch and the job ends with the page that opens the pull request.
func TestAFolderOnBitbucketWithoutAConnectionPushesAndLinks(t *testing.T) {
	target, err := factoryPublisherWith(t.TempDir(), noGitHub(t))(context.Background(), factory.Item{Repo: bitbucketCheckout(t)})
	if err != nil {
		t.Fatal(err)
	}
	linker, ok := target.Source.(factoryrun.PullRequestLinker)
	if !ok {
		t.Fatalf("source = %T, want one that links to a new pull request", target.Source)
	}
	if got, want := linker.PullRequestLink(factory.Item{}, "factory/12-fix"), "https://bitbucket.org/acme/widget/pull-requests/new?source=factory%2F12-fix&t=1"; got != want {
		t.Fatalf("link = %q, want %q", got, want)
	}
	if git, ok := target.Git.(factoryrun.ExecGit); !ok || git.Token != nil {
		t.Fatalf("git = %+v, want the person's own git", target.Git)
	}
}
