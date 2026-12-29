package run

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/record"
	"github.com/Agent-Field/codeaf/internal/factory/store"
)

// A POST STAGE ON BITBUCKET CITES THIS COMPUTER'S APPROVAL. With no forge
// login here, the computer's approval is the only one a Bitbucket job can
// have, so a pipeline's pr or comment verb posts on it, its trailer saying
// computer. A job on GitHub still refuses it.
func TestAPostStageOnBitbucketPostsOnThisComputersApproval(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec, err := record.Open(st, record.Options{})
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://bitbucket.org/acme/widget.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", folder}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	it := item()
	it.Repo, it.Product = folder, ""
	if _, err := rec.Append(context.Background(), record.Event{Kind: record.Approved, Job: it.ID, Actor: record.Actor{Kind: record.ActorComputer}}); err != nil {
		t.Fatal(err)
	}
	src := &fakeSource{}
	ex := NewPostExecutorWith(PostOptions{Record: rec, Source: func(string) factory.Source { return src }})
	if _, err := ex.Run(context.Background(), Job{Item: it, Stage: factory.Stage{Ask: "comment: looks right"}}); err != nil {
		t.Fatalf("post on Bitbucket = %v, want it posted on this computer's approval", err)
	}
	if len(src.got) != 1 || !strings.Contains(src.got[0].Body, "computer") {
		t.Fatalf("comment = %+v, want it to cite this computer's approval", src.got)
	}

	github := item()
	src.got = nil
	if _, err := ex.Run(context.Background(), Job{Item: github, Stage: factory.Stage{Ask: "comment: looks right"}}); !errors.Is(err, ErrLocalApproval) || len(src.got) != 0 {
		t.Fatalf("post on GitHub = %v writes %+v, want ErrLocalApproval and nothing written", err, src.got)
	}
}

// A repository the floor watches as Bitbucket's posts on this computer's
// approval too; the post executor asks the floor, not the worker's mirror.
func TestAPostStageOnABitbucketRepositoryPostsOnThisComputersApproval(t *testing.T) {
	mirror, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec, err := record.Open(mirror, record.Options{})
	if err != nil {
		t.Fatal(err)
	}
	floor, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := floor.SetRepos([]string{"team/api"}); err != nil {
		t.Fatal(err)
	}
	if err := floor.SetRepoForges(map[string]string{"team/api": factory.ForgeBitbucket}); err != nil {
		t.Fatal(err)
	}
	it := item()
	it.Repo, it.Product = "team/api", ""
	if _, err := rec.Append(context.Background(), record.Event{Kind: record.Approved, Job: it.ID, Actor: record.Actor{Kind: record.ActorComputer}}); err != nil {
		t.Fatal(err)
	}
	src := &fakeSource{}
	ex := NewPostExecutorWith(PostOptions{Record: rec, Source: func(string) factory.Source { return src }, OnBitbucket: floor.OnBitbucket})
	if _, err := ex.Run(context.Background(), Job{Item: it, Stage: factory.Stage{Ask: "comment: looks right"}}); err != nil || len(src.got) != 1 {
		t.Fatalf("post = %v writes %+v, want it posted on this computer's approval", err, src.got)
	}
}
