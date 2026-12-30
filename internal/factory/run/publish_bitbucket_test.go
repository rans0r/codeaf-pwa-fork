package run

import (
	"context"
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

// reviewSource posts a watch job's findings and records what it was handed.
type reviewSource struct {
	fakeSource
	posted []factory.ReviewComment
	report string
}

func (s *reviewSource) PostReview(_ context.Context, it factory.Item, comments []factory.ReviewComment, before func(context.Context) error) (string, error) {
	if err := before(context.Background()); err != nil {
		return "", err
	}
	s.posted = append(s.posted, comments...)
	return it.Watch.Pull.URL, nil
}

func (s *reviewSource) PostReport(_ context.Context, it factory.Item, text string, before func(context.Context) error) (string, error) {
	if err := before(context.Background()); err != nil {
		return "", err
	}
	s.report = text
	return it.Watch.Pull.URL + "#comment-1", nil
}

// watchRig is a landed watch job whose finished step reported findings.
func watchRig(t *testing.T, publish string) (publishRig, *reviewSource, string) {
	t.Helper()
	const pr = "https://bitbucket.org/team/api/pull-requests/7"
	g := newPublishRig(t, factory.Item{
		Kind: factory.KindIssue, Repo: "team/api", Title: "Review my PRs · PR #7: Fix login", URL: pr,
		Origin: "watch:0a1b2c3d", SourceRef: "watch:0a1b2c3d:" + factory.PullKey("team/api", 7, "0123456789ab"),
		Watch: &factory.WatchJob{ID: "0a1b2c3d", Publish: publish, Pull: &factory.PullTarget{Repo: "team/api", Number: 7, Commit: "0123456789ab", URL: pr}},
	})
	src := &reviewSource{}
	g.r.opts.Source = func(string) factory.Source { return src }
	g.r.opts.OnBitbucket = func(factory.Item) bool { return true }
	head := mustGit(t, g.dir, "rev-parse", "HEAD")
	if err := g.st.Update(g.id, func(it *factory.Item) error {
		it.HeadCommit = head
		it.Stream.Phases = append(it.Stream.Phases, factory.Phase{Name: "critique", State: factory.PhaseDone, Result: &factory.StageResult{Done: true, Output: "Two issues.",
			Comments: []factory.ReviewComment{{Path: "api/login.go", Line: 42, Text: "Unchecked error; return it."}}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Publish(g.id, computerTrailer+" "+head); err != nil {
		t.Fatal(err)
	}
	return g, src, pr
}

// A WATCH JOB PUBLISHES THE WAY ITS WATCH SAID, on the pull request it is
// about, and never pushes or opens a pull request: line comments each on its
// line, a report as one comment, or nothing at all.
func TestAnApprovedWatchJobPublishesAsItsWatchSaidAndPushesNothing(t *testing.T) {
	for _, tc := range []struct {
		publish, link, last string
		comments            int
		report              string
	}{
		{factory.PublishLineComments, "", "posted 1 review comment · ", 1, ""},
		{factory.PublishComment, "#comment-1", "posted the report as a comment · ", 0, "Two issues."},
		{factory.PublishNothing, "", "approved · this watch posts nothing", 0, ""},
	} {
		g, src, pr := watchRig(t, tc.publish)
		done := g.settle(t)
		want := pr + tc.link
		if done.State != factory.StateShipped || done.PullRequest != nil || done.CommentURL != want || done.PublishError != "" {
			t.Fatalf("%s: state %q pr %+v comment %q error %q", tc.publish, done.State, done.PullRequest, done.CommentURL, done.PublishError)
		}
		if len(src.posted) != tc.comments || src.report != tc.report || len(src.got) != 0 {
			t.Fatalf("%s: posted %+v, report %q, wrote %+v", tc.publish, src.posted, src.report, src.got)
		}
		if out := mustGit(t, g.bare, "for-each-ref"); out != "" {
			t.Fatalf("%s: a watch job pushed: %s", tc.publish, out)
		}
		if last := done.Stream.Log[len(done.Stream.Log)-1].Text; !strings.Contains(last, tc.last) {
			t.Fatalf("%s: last line = %q", tc.publish, last)
		}
	}
}
