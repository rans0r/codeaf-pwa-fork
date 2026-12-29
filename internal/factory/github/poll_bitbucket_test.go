package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/store"
	forge "github.com/Agent-Field/codeaf/internal/praf/github"
)

// watchingSource records which repositories the poll watches and reads
// nothing.
type watchingSource struct{ watched []string }

func (s *watchingSource) Name() string { return Name }
func (s *watchingSource) Read(context.Context, string) ([]factory.Item, string, error) {
	return nil, "", nil
}
func (s *watchingSource) Write(context.Context, factory.Action) (factory.Receipt, error) {
	return factory.Receipt{}, factory.ErrReadOnly
}
func (s *watchingSource) Watch(repos []string) { s.watched = repos }

// THE GITHUB POLL ASKS GITHUB ONLY ABOUT GITHUB'S REPOSITORIES. A watched
// Bitbucket repository asked of GitHub is a 404 every minute, or a different
// repository of the same name; its work comes in another way.
func TestTheGitHubPollLeavesBitbucketRepositoriesAlone(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetRepos([]string{"acme/web", "team/api"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRepoForges(map[string]string{"team/api": factory.ForgeBitbucket}); err != nil {
		t.Fatal(err)
	}
	src := &watchingSource{}
	if _, err := PollOnce(context.Background(), src, st, "", time.Now); err != nil {
		t.Fatal(err)
	}
	if len(src.watched) != 1 || src.watched[0] != "acme/web" {
		t.Fatalf("the poll watched %v, want acme/web alone", src.watched)
	}
	if facts, ok := SourceFacts(st, time.Now()); ok && len(facts.Repos) != 1 {
		t.Fatalf("the github source row names %v", facts.Repos)
	}
	// A floor watching only Bitbucket polls nothing of GitHub.
	if err := st.SetRepos([]string{"team/api"}); err != nil {
		t.Fatal(err)
	}
	src = &watchingSource{}
	if _, err := PollOnce(context.Background(), src, st, "", time.Now); err != nil {
		t.Fatal(err)
	}
	if src.watched != nil {
		t.Fatalf("a floor watching only Bitbucket had the GitHub poll watch %v", src.watched)
	}
}

// A BITBUCKET REPOSITORY'S PULL REQUEST IS NEVER ASKED OF GITHUB. The GitHub
// follow pass reads every job's pull request by the job's owner/name, so a
// Bitbucket job's #9 would be read from github.com's team/api: a 404 every
// pass, or another repository's pull request written onto the job.
func TestTheGitHubFollowLeavesBitbucketPullRequestsAlone(t *testing.T) {
	asked := 0
	transport := checkTransport(func(r *http.Request) (*http.Response, error) {
		asked++
		t.Errorf("GitHub was asked %s %s", r.Method, r.URL)
		w := httptest.NewRecorder()
		w.WriteHeader(404)
		return w.Result(), nil
	})
	api := forge.NewClient(t.Name()).WithBaseURL("http://github.test").WithHTTPClient(&http.Client{Transport: transport}).WithSleep(func(context.Context, time.Duration) error { return nil })
	st := openStore(t)
	if err := st.SetRepos([]string{"team/api"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRepoForges(map[string]string{"team/api": factory.ForgeBitbucket}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Create(factory.Item{Repo: "team/api", Kind: factory.KindIssue, Num: 1, State: factory.StateShipped, Publish: "pr", HeadCommit: "head", PullRequest: &factory.PullRequest{Number: 9, State: factory.PROpen, HeadSHA: "head"}, Stream: &factory.Stream{}}); err != nil {
		t.Fatal(err)
	}
	if err := followOpened(context.Background(), New(api, nil, nil), st); err != nil {
		t.Fatal(err)
	}
	if asked != 0 {
		t.Fatalf("GitHub was asked %d times about a Bitbucket pull request", asked)
	}
}
