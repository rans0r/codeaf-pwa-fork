package bitbucket_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/bitbucket"
)

// THE PULL REQUESTS A PERSON IS ASKED TO REVIEW are a repository's open ones
// that name them among the reviewers. Bitbucket is asked for exactly those,
// and an answer is checked again here, so a server that ignored the filter
// files no job the watch did not ask for.
func TestOpenPullsForAReviewerNameThatReviewer(t *testing.T) {
	f := newFake(t)
	f.on(http.MethodGet, repoPath+"/pullrequests", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") != "OPEN" || !strings.Contains(q.Get("q"), `reviewers.uuid="{me}"`) {
			t.Errorf("query = %v, want open pull requests with {me} among the reviewers", q)
		}
		asked := pullPayload(7, "OPEN", false)
		asked["reviewers"] = []any{map[string]any{"uuid": "{me}"}}
		asked["author"] = map[string]any{"display_name": "Carol Coder", "nickname": "carol"}
		other := pullPayload(8, "OPEN", false)
		reply(w, http.StatusOK, map[string]any{"values": []any{asked, other}})
	})
	pulls, err := f.client().OpenPulls(context.Background(), "acme", "widgets", "{me}")
	if err != nil {
		t.Fatal(err)
	}
	if len(pulls) != 1 || pulls[0].ID != 7 || pulls[0].Author != "Carol Coder" || pulls[0].SourceCommit != headFull[:12] || pulls[0].URL != prURL(7) {
		t.Fatalf("review requests = %+v, want only #7, with its author and head", pulls)
	}
}

// A REVIEW COMMENT sits on one line of one file of the pull request's change,
// the way a person's review comment does.
func TestAReviewCommentIsPostedOnItsFileAndLine(t *testing.T) {
	f := newFake(t)
	f.json(http.MethodPost, repoPath+"/pullrequests/7/comments", http.StatusCreated, map[string]any{
		"id": 31, "links": map[string]any{"html": map[string]any{"href": prURL(7) + "#comment-31"}},
	})
	got, err := f.client().ReviewComment(context.Background(), "acme", "widgets", 7, bitbucket.LineComment{Path: "api/login.go", Line: 42, Text: "Token compared with ==; use subtle.ConstantTimeCompare."})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != 31 || got.URL != prURL(7)+"#comment-31" {
		t.Fatalf("comment = %+v", got)
	}
	body := f.body(http.MethodPost + " " + repoPath + "/pullrequests/7/comments")
	inline, _ := body["inline"].(map[string]any)
	content, _ := body["content"].(map[string]any)
	if inline["path"] != "api/login.go" || inline["to"] != float64(42) || content["raw"] != "Token compared with ==; use subtle.ConstantTimeCompare." {
		t.Fatalf("sent %v, want the text on api/login.go line 42", body)
	}
}

// A REVIEW IS POSTED AS ITS COMMENTS AND NOTHING ELSE, each on its line; a
// line Bitbucket will not anchor is said on the pull request with its place,
// and the rest still go.
func TestAReviewIsPostedAsItsLineComments(t *testing.T) {
	f := newFake(t)
	posted := 0
	f.on(http.MethodPost, repoPath+"/pullrequests/7/comments", func(w http.ResponseWriter, r *http.Request) {
		posted++
		if posted == 1 {
			reply(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "line not in diff"}})
			return
		}
		reply(w, http.StatusCreated, map[string]any{"id": posted})
	})
	it := factory.Item{ID: 3, URL: prURL(7), Watch: &factory.WatchJob{ID: "0a1b2c3d", Publish: factory.PublishLineComments, Pull: &factory.PullTarget{Repo: "acme/widgets", Number: 7, Commit: headFull[:12]}}}
	comments := []factory.ReviewComment{
		{Path: "api/old.go", Line: 900, Text: "Dead branch; remove it."},
		{Path: "api/login.go", Line: 42, Text: "Unchecked error; return it."},
	}
	checked := false
	url, err := f.source("acme/widgets").PostReview(context.Background(), it, comments, func(context.Context) error { checked = true; return nil })
	if err != nil || url != prURL(7) || !checked {
		t.Fatalf("PostReview = %q, %v (checked %v)", url, err, checked)
	}
	f.mu.Lock()
	bodies := f.bodies[http.MethodPost+" "+repoPath+"/pullrequests/7/comments"]
	f.mu.Unlock()
	if len(bodies) != 3 {
		t.Fatalf("sent %d comments, want the refused one again and the second", len(bodies))
	}
	general, _ := bodies[1]["content"].(map[string]any)
	if bodies[1]["inline"] != nil || general["raw"] != "api/old.go:900: Dead branch; remove it." {
		t.Fatalf("the refused line was said as %v", bodies[1])
	}
	last, _ := bodies[2]["content"].(map[string]any)
	if last["raw"] != "Unchecked error; return it." {
		t.Fatalf("a comment carried more than its words: %v", bodies[2])
	}
	if _, err := f.source("acme/other").PostReview(context.Background(), it, comments, nil); err == nil {
		t.Fatal("a review was posted on a repository nobody watches")
	}
}

// A REPORT IS POSTED AS ONE COMMENT on the pull request, in its own words.
func TestAReportIsPostedAsOneComment(t *testing.T) {
	f := newFake(t)
	f.json(http.MethodPost, repoPath+"/pullrequests/7/comments", http.StatusCreated, map[string]any{
		"id": 5, "links": map[string]any{"html": map[string]any{"href": prURL(7) + "#comment-5"}},
	})
	it := factory.Item{ID: 3, Watch: &factory.WatchJob{ID: "0a1b2c3d", Publish: factory.PublishComment, Pull: &factory.PullTarget{Repo: "acme/widgets", Number: 7, Commit: headFull[:12]}}}
	url, err := f.source("acme/widgets").PostReport(context.Background(), it, "Two risks: no tests for refunds; the tax rounding moved.", nil)
	if err != nil || url != prURL(7)+"#comment-5" {
		t.Fatalf("PostReport = %q, %v", url, err)
	}
	content, _ := f.body(http.MethodPost + " " + repoPath + "/pullrequests/7/comments")["content"].(map[string]any)
	if content["raw"] != "Two risks: no tests for refunds; the tax rounding moved." {
		t.Fatalf("posted %v", content)
	}
}
