package run

import (
	"errors"
	"strings"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/store"
)

const computerTrailer = "Factory-Approval: evt_0123abcd computer"

// bitbucketFolder is a folder whose origin names bitbucket.org. Only its
// address is read; the rig's own worktree pushes to a local bare remote.
func bitbucketFolder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "origin", "https://bitbucket.org/acme/widget.git")
	return dir
}

func TestTrailerCommitReadsAComputerApprovalsHead(t *testing.T) {
	head := "0123456789abcdef0123456789abcdef01234567"
	if got := TrailerCommit(computerTrailer + " " + head); got != head {
		t.Fatalf("TrailerCommit = %q, want %q", got, head)
	}
	if got := TrailerCommit("Factory-Approval: evt_0123abcd someone " + head); got != "" {
		t.Fatalf("a malformed trailer answered %q", got)
	}
}

func TestAComputerApprovalPublishesAFolderJobOnBitbucket(t *testing.T) {
	g := newPublishRig(t, factory.Item{Num: 12, Kind: factory.KindIssue, Repo: bitbucketFolder(t), Title: "Fix it"})
	mustGit(t, g.dir, "add", "ledger.go")
	mustGit(t, g.dir, "commit", "-q", "-m", "approved work")
	head := mustGit(t, g.dir, "rev-parse", "HEAD")
	if err := g.st.Update(g.id, func(it *factory.Item) error { it.HeadCommit = head; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Publish(g.id, computerTrailer+" "+head); err != nil {
		t.Fatalf("Publish = %v, want a computer approval to publish a Bitbucket folder job", err)
	}
	if opened := g.settle(t); opened.State != factory.StateShipped || opened.PullRequest == nil {
		t.Fatalf("publish = state %q status %+v pr %+v", opened.State, opened.PublishStatus, opened.PullRequest)
	}
	if pushed := mustGit(t, g.bare, "rev-parse", "refs/heads/"+branchFor(g.item(t))); pushed != head {
		t.Fatalf("pushed %s instead of approved %s", pushed, head)
	}
}

func TestAComputerApprovalStillPublishesNoRepositoryJob(t *testing.T) {
	g := newPublishRig(t, factory.Item{Num: 12, Kind: factory.KindIssue, Repo: "acme/api", Title: "Fix it"})
	if err := g.r.Publish(g.id, computerTrailer+" 0123456789abcdef0123456789abcdef01234567"); !errors.Is(err, ErrLocalApproval) {
		t.Fatalf("Publish = %v, want ErrLocalApproval", err)
	}
}

// linkSource opens no pull request: it can only say where a person opens one,
// as Bitbucket does for a computer with no Bitbucket API connection.
type linkSource struct{ fakeSource }

func (l *linkSource) PullRequestLink(_ factory.Item, branch string) string {
	return "https://bitbucket.org/acme/widget/pull-requests/new?source=" + branch
}

// WITH NO API TO OPEN A PULL REQUEST, THE PUSH IS THE PUBLISH. The approved
// head is pushed with the person's own git, and the job finishes with the
// link that opens the pull request, writing nothing to the source.
func TestAPublishWithNoPullRequestAPIPushesAndFinishesWithTheLink(t *testing.T) {
	g := newPublishRig(t, factory.Item{Num: 12, Kind: factory.KindIssue, Repo: bitbucketFolder(t), Title: "Fix it"})
	link := &linkSource{}
	g.r.opts.Source = func(string) factory.Source { return link }
	mustGit(t, g.dir, "add", "ledger.go")
	mustGit(t, g.dir, "commit", "-q", "-m", "approved work")
	head := mustGit(t, g.dir, "rev-parse", "HEAD")
	if err := g.st.Update(g.id, func(it *factory.Item) error { it.HeadCommit = head; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Publish(g.id, computerTrailer+" "+head); err != nil {
		t.Fatal(err)
	}
	done := g.settle(t)
	branch := branchFor(done)
	if done.State != factory.StateShipped || done.PullRequest != nil || done.PublishError != "" {
		t.Fatalf("job = state %q pr %+v error %q", done.State, done.PullRequest, done.PublishError)
	}
	if pushed := mustGit(t, g.bare, "rev-parse", "refs/heads/"+branch); pushed != head {
		t.Fatalf("pushed %s instead of approved %s", pushed, head)
	}
	if len(link.got) != 0 {
		t.Fatalf("the source was written to: %+v", link.got)
	}
	want := "pushed " + branch + " · open the pull request: https://bitbucket.org/acme/widget/pull-requests/new?source=" + branch
	if last := done.Stream.Log[len(done.Stream.Log)-1].Text; !strings.Contains(last, want) {
		t.Fatalf("last line = %q, want %q", last, want)
	}
}

// A REPOSITORY WATCHED AS BITBUCKET'S PUBLISHES ON A COMPUTER APPROVAL, as a
// folder on Bitbucket does. The worker runs on its own mirror of the job,
// which knows nothing of which host each repository is on: that is the
// floor's, and the runner asks the floor ([Options.OnBitbucket]).
func TestAComputerApprovalPublishesABitbucketRepositoryJob(t *testing.T) {
	g := newPublishRig(t, factory.Item{Num: 12, Kind: factory.KindIssue, Repo: "team/api", Title: "Fix it"})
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
	g.r.opts.OnBitbucket = floor.OnBitbucket
	mustGit(t, g.dir, "add", "ledger.go")
	mustGit(t, g.dir, "commit", "-q", "-m", "approved work")
	head := mustGit(t, g.dir, "rev-parse", "HEAD")
	if err := g.st.Update(g.id, func(it *factory.Item) error { it.HeadCommit = head; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Publish(g.id, computerTrailer+" "+head); err != nil {
		t.Fatalf("Publish = %v, want a computer approval to publish a Bitbucket repository job", err)
	}
	if opened := g.settle(t); opened.State != factory.StateShipped || opened.PullRequest == nil {
		t.Fatalf("publish = state %q status %+v pr %+v", opened.State, opened.PublishStatus, opened.PullRequest)
	}
}
