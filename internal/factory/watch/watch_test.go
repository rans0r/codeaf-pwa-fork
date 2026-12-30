package watch

import (
	"strings"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/route"
)

func reviewWatch() Watch {
	return Watch{
		ID: "0a1b2c3d", Name: " Review   my PRs ", Source: SourceBitbucketPulls,
		Repos:   []string{"team/api", "team/api"},
		Filter:  Filter{Reviewer: "Me"},
		Steps:   []string{"critique: review the change at its head; report each finding on its line", "security: look for injection and leaked secrets"},
		Publish: factory.PublishLineComments,
	}
}

func TestACleanWatchRunsItsStepsThenProofAndWaitsInBacklog(t *testing.T) {
	w, err := Clean(reviewWatch())
	if err != nil {
		t.Fatal(err)
	}
	if w.Name != "Review my PRs" || len(w.Repos) != 1 || w.Filter.Reviewer != Me || w.Start != route.StartBacklog {
		t.Fatalf("cleaned %+v", w)
	}
	stages := w.Stages()
	if len(stages) != 3 || stages[0].Name != "critique" || stages[1].Name != "security" || stages[2].Name != factory.ProofName {
		t.Fatalf("stages %+v", stages)
	}
	if _, ok := w.Rule(); ok {
		t.Fatal("a Backlog watch made a routing rule")
	}
	w.Start = route.StartAsk
	rule, ok := w.Rule()
	if !ok || rule.Then.Start != route.StartAsk || rule.When.Sources[0] != "watch:0a1b2c3d" {
		t.Fatalf("rule %+v", rule)
	}
	if _, err := route.Clean([]route.Rule{rule}); err != nil {
		t.Fatalf("the router refuses the watch's rule: %v", err)
	}
	job := w.Job(&factory.PullTarget{Repo: "team/api", Number: 7, Commit: "abc1234"})
	it := factory.Item{Kind: factory.KindIssue, Watch: job}
	if got := factory.DefaultRecipe().ForJob(it); len(got) != 3 || got[0].Name != "critique" {
		t.Fatalf("a watch job starts on %+v", got)
	}
	if !factory.CommentsStage(it, "security") || factory.CommentsStage(it, "proof") {
		t.Fatal("comments are offered to the wrong steps")
	}
}

func TestAWatchThatCannotWorkIsRefusedInOneSentence(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Watch)
		says string
	}{
		"no steps":       {func(w *Watch) { w.Steps = nil }, "at least one step"},
		"placed step":    {func(w *Watch) { w.Steps = []string{"after review, check it"} }, "order given"},
		"twin steps":     {func(w *Watch) { w.Steps = []string{"check: a", "check: b"} }, "two steps"},
		"proof step":     {func(w *Watch) { w.Steps = []string{"proof: show it"} }, "two steps"},
		"no repo":        {func(w *Watch) { w.Repos = nil }, "repository"},
		"bad repo":       {func(w *Watch) { w.Repos = []string{"api"} }, "workspace/name"},
		"other reviewer": {func(w *Watch) { w.Filter.Reviewer = "carol" }, `"me"`},
		"pushes":         {func(w *Watch) { w.Publish = "pull-request" }, "publishes line-comments"},
		"bad start":      {func(w *Watch) { w.Start = "now" }, "backlog, ask or auto"},
		"bad source":     {func(w *Watch) { w.Source = "email" }, "source must be"},
		"bad id":         {func(w *Watch) { w.ID = "x" }, "eight hex"},
	} {
		w := reviewWatch()
		tc.edit(&w)
		if _, err := Clean(w); err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: %v, want it to say %q", name, err, tc.says)
		}
	}
}

func TestTheFilterReadsAuthorBranchTextAndDrafts(t *testing.T) {
	me := []string{"David F", "davidf"}
	p := Pull{Title: "Fix checkout tax", Description: "rounds totals", Author: []string{"David F", "davidf"}, TargetBranch: "main"}
	for name, tc := range map[string]struct {
		f    Filter
		want bool
	}{
		"empty":         {Filter{}, true},
		"author me":     {Filter{Authors: []string{"me"}}, true},
		"author other":  {Filter{Authors: []string{"carol"}}, false},
		"branch":        {Filter{TargetBranches: []string{"main"}}, true},
		"other branch":  {Filter{TargetBranches: []string{"release"}}, false},
		"text in body":  {Filter{Text: []string{"TOTALS"}}, true},
		"text missing":  {Filter{Text: []string{"refund"}}, false},
		"all must hold": {Filter{Authors: []string{"me"}, TargetBranches: []string{"release"}}, false},
	} {
		if got := tc.f.Matches(p, me); got != tc.want {
			t.Errorf("%s: matches = %v", name, got)
		}
	}
	p.Draft = true
	if (Filter{}).Matches(p, me) || !(Filter{Drafts: true}).Matches(p, me) {
		t.Error("drafts are filed only when asked for")
	}
	if !(Filter{Authors: []string{"Me"}}).NeedsMe() || (Filter{Authors: []string{"carol"}}).NeedsMe() {
		t.Error("NeedsMe misread the filter")
	}
}
