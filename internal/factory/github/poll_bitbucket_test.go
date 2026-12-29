package github

import (
	"context"
	"testing"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/store"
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
