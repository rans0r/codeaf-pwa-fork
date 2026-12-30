package bitbucket_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/bitbucket"
	"github.com/Agent-Field/codeaf/internal/factory/watch"
)

func reviewWatch(t *testing.T, edit func(*watch.Watch)) watch.Watch {
	t.Helper()
	w := watch.Watch{ID: "0a1b2c3d", Name: "Review my PRs", Source: watch.SourceBitbucketPulls, Repos: []string{"acme/locked", "acme/widgets", "acme/gone"},
		Filter: watch.Filter{Reviewer: "me"}, Steps: []string{"critique: review it"}, Instructions: "Hold it to our style guide.", Publish: factory.PublishLineComments}
	if edit != nil {
		edit(&w)
	}
	w, err := watch.Clean(w)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// EVERY HEAD OF A PULL REQUEST THE WATCH'S FILTER HOLDS FOR IS ITS OWN JOB, on
// each of its repositories the factory still watches; a draft is not asking
// yet, and one repository Bitbucket refuses does not hold back the others.
func TestAWatchFilesOneJobPerHeadOfEachMatch(t *testing.T) {
	f := newFake(t)
	f.json(http.MethodGet, "/2.0/user", http.StatusOK, map[string]any{"uuid": "{me}", "display_name": "Dev"})
	f.on(http.MethodGet, repoPath+"/pullrequests", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("q"), `reviewers.uuid="{me}"`) {
			t.Errorf("query = %v, want the reviewer filter", r.URL.Query())
		}
		asked := pullPayload(7, "OPEN", false)
		asked["reviewers"] = []any{map[string]any{"uuid": "{me}"}}
		draft := pullPayload(9, "OPEN", true)
		draft["reviewers"] = []any{map[string]any{"uuid": "{me}"}}
		reply(w, http.StatusOK, map[string]any{"values": []any{asked, draft}})
	})
	f.json(http.MethodGet, "/2.0/repositories/acme/locked/pullrequests", http.StatusForbidden, map[string]any{"error": map[string]any{"message": "no"}})
	feed := &bitbucket.PullsFeed{API: f.client(), Watch: reviewWatch(t, nil), Watched: func(repo string) bool { return repo != "acme/gone" }}

	entries, next, err := feed.Fetch(context.Background(), "c1")
	if err == nil || !strings.Contains(err.Error(), "acme/locked") {
		t.Fatalf("the refused repository was not reported: %v", err)
	}
	if next != "c1" || len(entries) != 1 || feed.Name() != "watch:0a1b2c3d" {
		t.Fatalf("entries %+v, cursor %q", entries, next)
	}
	e := entries[0]
	if e.Source != "watch:0a1b2c3d" || e.Repo != "acme/widgets" || e.Trust != factory.TierCollab || len(e.Labels) != 0 {
		t.Fatalf("entry = %+v", e)
	}
	if e.ExternalID != factory.PullKey("acme/widgets", 7, headFull[:12]) || e.URL != prURL(7) || e.Title != "Review my PRs · PR #7: Fix login" {
		t.Fatalf("entry names %q %q %q", e.ExternalID, e.URL, e.Title)
	}
	if e.Watch == nil || e.Watch.Pull == nil || e.Watch.Pull.Number != 7 || e.Watch.Publish != factory.PublishLineComments || len(e.Watch.Stages) != 2 {
		t.Fatalf("stamp = %+v", e.Watch)
	}
	if !strings.HasPrefix(e.Body, "Hold it to our style guide.") || !strings.Contains(e.Body, "git diff origin/main..."+headFull[:12]) || !strings.Contains(e.Body, "Proof of the fix.") {
		t.Fatalf("body = %s", e.Body)
	}
}

// A WATCH THAT NAMES NOBODY ASKS NOBODY: it reads every open pull request,
// needs no account scope, and its own filter decides.
func TestAWatchWithoutMeReadsEveryOpenPullRequest(t *testing.T) {
	f := newFake(t)
	f.on(http.MethodGet, repoPath+"/pullrequests", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "" {
			t.Errorf("query = %v, want no reviewer filter", r.URL.Query())
		}
		release := pullPayload(8, "OPEN", false)
		release["destination"] = map[string]any{"branch": map[string]any{"name": "release"}, "commit": map[string]any{"hash": baseFull[:12]}}
		reply(w, http.StatusOK, map[string]any{"values": []any{pullPayload(7, "OPEN", false), release}})
	})
	w := reviewWatch(t, func(w *watch.Watch) {
		w.Repos, w.Filter = []string{"acme/widgets"}, watch.Filter{TargetBranches: []string{"release"}}
	})
	entries, _, err := (&bitbucket.PullsFeed{API: f.client(), Watch: w}).Fetch(context.Background(), "")
	if err != nil || len(entries) != 1 || entries[0].Watch.Pull.Number != 8 {
		t.Fatalf("entries %+v, %v", entries, err)
	}
	for _, call := range f.called() {
		if strings.HasSuffix(call, "/2.0/user") {
			t.Fatal("a watch that names nobody asked whose token it is")
		}
	}
}
