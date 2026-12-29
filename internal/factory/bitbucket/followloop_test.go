package bitbucket_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/bitbucket"
	"github.com/Agent-Field/codeaf/internal/factory/store"
)

// A BITBUCKET PULL REQUEST IS FOLLOWED AFTER IT OPENS, as GitHub's are after
// each poll: a merge made on Bitbucket reaches the job, which then reads
// merged and done. A job on GitHub is never asked of Bitbucket.
func TestThePullRequestsOfBitbucketJobsAreFollowed(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetRepos([]string{"acme/widgets", "acme/web"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRepoForges(map[string]string{"acme/widgets": factory.ForgeBitbucket}); err != nil {
		t.Fatal(err)
	}
	open := factory.PullRequest{Number: 9, URL: prURL(9), State: factory.PROpen, HeadSHA: headFull}
	job, err := st.Create(factory.Item{Kind: factory.KindIssue, Repo: "acme/widgets", Title: "Fix login", State: factory.StateShipped, Publish: "pr", HeadCommit: headFull, PullRequest: &open})
	if err != nil {
		t.Fatal(err)
	}
	github := factory.PullRequest{Number: 4, URL: "https://github.com/acme/web/pull/4", State: factory.PROpen}
	if _, err := st.Create(factory.Item{Kind: factory.KindIssue, Repo: "acme/web", Title: "Other", State: factory.StateShipped, Publish: "pr", PullRequest: &github}); err != nil {
		t.Fatal(err)
	}

	f := newFake(t)
	followRoutes(f, pullPayload(9, "MERGED", false), []any{}, []any{map[string]any{"status": "modified", "new": map[string]any{"path": "a.go"}}})
	f.on(http.MethodGet, repoPath+"/pullrequests/9/diff", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("diff --git a/a.go b/a.go\n"))
	})
	if err := bitbucket.FollowOpened(context.Background(), f.source(), st); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PullRequest == nil || got.PullRequest.State != factory.PRMerged || got.DoneAt.IsZero() {
		t.Fatalf("after a merge on Bitbucket the job reads pr %+v done %v", got.PullRequest, got.DoneAt)
	}
	for _, call := range f.called() {
		if call == "GET /2.0/repositories/acme/web/pullrequests/4" {
			t.Fatal("a GitHub job's pull request was asked of Bitbucket")
		}
	}
}
