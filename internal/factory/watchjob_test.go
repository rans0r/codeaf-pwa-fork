package factory

import (
	"strings"
	"testing"
)

func TestAWatchJobNamesItsPullRequest(t *testing.T) {
	it := Item{Watch: &WatchJob{ID: "0a1b2c3d", Publish: PublishLineComments, Pull: &PullTarget{Repo: "team/api", Number: 7, Commit: "0123456789ab"}}}
	pull, ok := ReviewTarget(it)
	if !ok || pull.Repo != "team/api" || pull.Number != 7 || !ReviewJob(it) {
		t.Fatalf("ReviewTarget = %+v %v", pull, ok)
	}
	for _, other := range []Item{{}, {Watch: &WatchJob{ID: "0a1b2c3d"}}} {
		if ReviewJob(other) {
			t.Fatalf("%+v read as a pull request's job", other)
		}
	}
	if PullKey("team/api", 7, "0123456789AB") != "team/api#7@0123456789ab" {
		t.Fatal("a pull request's key changed")
	}
}

func TestReviewCommentsAreAFindingOnAFileAndLine(t *testing.T) {
	got, why := CleanReviewComments([]ReviewComment{{Path: "./api/login.go", Line: 3, Text: "  Unchecked error.  "}})
	if why != "" || len(got) != 1 || got[0].Path != "api/login.go" || got[0].Text != "Unchecked error." {
		t.Fatalf("clean = %+v %q", got, why)
	}
	for _, bad := range []ReviewComment{
		{Path: "", Line: 1, Text: "x"},
		{Path: "/etc/passwd", Line: 1, Text: "x"},
		{Path: "../up.go", Line: 1, Text: "x"},
		{Path: "a.go", Line: 0, Text: "x"},
		{Path: "a.go", Line: 1, Text: ""},
		{Path: "a.go", Line: 1, Text: strings.Repeat("x", ReviewCommentMostRunes+1)},
	} {
		if _, why := CleanReviewComments([]ReviewComment{bad}); why == "" {
			t.Fatalf("%+v was taken as a comment", bad)
		}
	}
	if _, why := CleanReviewComments(make([]ReviewComment, ReviewCommentsMost+1)); why == "" {
		t.Fatal("a review past the most comments was taken")
	}
}

// WHAT APPROVAL PUBLISHES is each step's last finished round, in step order:
// a step that ran again replaces its own earlier findings, a finding two
// steps both made is posted once, and proof's words are never posted.
func TestApprovalPublishesEachStepsLastFinishedRound(t *testing.T) {
	a := ReviewComment{Path: "a.go", Line: 1, Text: "first round"}
	b := ReviewComment{Path: "a.go", Line: 2, Text: "redone"}
	c := ReviewComment{Path: "b.go", Line: 9, Text: "leaked key"}
	it := Item{Stream: &Stream{Phases: []Phase{
		{Name: "critique", Result: &StageResult{Done: true, Comments: []ReviewComment{a}, Output: "old"}},
		{Name: "security", Result: &StageResult{Done: true, Comments: []ReviewComment{c}, Output: "one secret"}},
		{Name: "critique", Result: &StageResult{Done: true, Comments: []ReviewComment{b, c}, Output: "two issues"}},
		{Name: "critique", Result: &StageResult{Done: false, Comments: []ReviewComment{a}}},
		{Name: "proof", Result: &StageResult{Done: true, Comments: []ReviewComment{a}, Output: "proved"}},
	}}}
	got := ReviewCommentsOf(it)
	if len(got) != 2 || got[0] != b || got[1] != c {
		t.Fatalf("ReviewCommentsOf = %+v", got)
	}
	if report := WatchReport(it); report != "two issues\n\none secret" {
		t.Fatalf("WatchReport = %q", report)
	}
}
