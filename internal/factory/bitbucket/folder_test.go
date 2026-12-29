package bitbucket_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
)

// gitFolder is a real git repository whose origin is remote, as a folder job
// on this computer would have.
func gitFolder(t *testing.T, remote string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", remote}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

func TestFolderJobOpensItsPullRequestOnTheFoldersOrigin(t *testing.T) {
	const widget = "/2.0/repositories/acme/widget"
	f := newFake(t)
	f.json("GET", widget+"/pullrequests", 200, map[string]any{"values": []any{}})
	f.json("GET", widget, 200, map[string]any{"mainbranch": map[string]any{"name": "main"}})
	f.json("POST", widget+"/pullrequests", 201, pullPayload(3, "OPEN", true))

	it := factory.Item{ID: 7, Repo: gitFolder(t, "https://bitbucket.org/acme/widget.git"), Title: "Fix login"}
	got, err := f.source("acme/widget").Write(context.Background(), factory.Action{Verb: "open-pr", Item: it, Branch: "codeaf/job-7", Body: "Proof.", Draft: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Number != 3 {
		t.Fatalf("receipt = %+v", got)
	}
	if index(f.called(), "POST "+widget+"/pullrequests") < 0 {
		t.Fatalf("the pull request must be created on the folder's origin: %v", f.called())
	}
}

func TestFolderJobWhoseOriginIsNotOnBitbucketIsRefused(t *testing.T) {
	f := newFake(t)
	it := factory.Item{ID: 7, Repo: gitFolder(t, "https://github.com/acme/widget.git"), Title: "Fix login"}
	_, err := f.source("acme/widget").Write(context.Background(), factory.Action{Verb: "open-pr", Item: it, Branch: "b", Body: "x"})
	if err == nil {
		t.Fatal("want a refusal")
	}
	if len(f.called()) != 0 {
		t.Fatalf("nothing may be sent: %v", f.called())
	}
	it.PullRequest = &factory.PullRequest{Number: 3}
	if _, err := f.source("acme/widget").Follow(context.Background(), it); err == nil {
		t.Fatal("Follow must refuse a folder not on bitbucket.org")
	}
}
