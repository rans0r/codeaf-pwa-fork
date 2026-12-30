package store

import (
	"errors"
	"testing"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/route"
	"github.com/Agent-Field/codeaf/internal/factory/watch"
)

func aWatch(id, name string, start route.Start) watch.Watch {
	return watch.Watch{ID: id, Name: name, Source: watch.SourceBitbucketPulls, Repos: []string{"team/api"},
		Filter: watch.Filter{Reviewer: "me"}, Steps: []string{"critique: review it"}, Start: start, Publish: factory.PublishLineComments}
}

// A WATCH AND THE RULE THAT STARTS ITS JOBS ARE KEPT TOGETHER: saving an ask
// or auto watch puts its rule at the top of the routing table, above the
// person's own; turning it to Backlog or deleting it takes the rule away and
// leaves theirs as they were.
func TestAWatchKeepsItsStartRuleAtTheTopOfTheRoutingTable(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mine := route.Rule{Name: "jira bugs", When: route.Match{Sources: []string{"jira"}}, Then: route.Action{Start: route.StartAsk}}
	if _, err := st.SetRoutes([]route.Rule{mine}, factory.RulesChange{}, nil); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	saved, err := st.SaveWatch(aWatch("0a1b2c3d", "Review my PRs", route.StartAuto), "computer", now)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Made != now || saved.Start != route.StartAuto {
		t.Fatalf("saved %+v", saved)
	}
	rules, _ := st.Routes()
	if len(rules) != 2 || rules[0].Name != watch.RuleName("0a1b2c3d") || rules[0].Then.Start != route.StartAuto || rules[1].Name != "jira bugs" {
		t.Fatalf("routing table %+v", rules)
	}
	later := now.Add(time.Hour)
	if _, err := st.SaveWatch(aWatch("0a1b2c3d", "Review my PRs", route.StartBacklog), "computer", later); err != nil {
		t.Fatal(err)
	}
	all, _ := st.Watches()
	if len(all) != 1 || !all[0].Made.Equal(now) || !all[0].Changed.Equal(later) {
		t.Fatalf("watches %+v", all)
	}
	if rules, _ := st.Routes(); len(rules) != 1 || rules[0].Name != "jira bugs" {
		t.Fatalf("a Backlog watch kept a rule: %+v", rules)
	}
	if _, err := st.SaveWatch(aWatch("0a1b2c3d", "Review my PRs", route.StartAsk), "computer", later); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteWatch("0a1b2c3d", "computer", later); err != nil {
		t.Fatal(err)
	}
	if all, _ := st.Watches(); len(all) != 0 {
		t.Fatalf("watches after delete %+v", all)
	}
	if rules, _ := st.Routes(); len(rules) != 1 || rules[0].Name != "jira bugs" {
		t.Fatalf("a deleted watch kept its rule: %+v", rules)
	}
	if err := st.DeleteWatch("0a1b2c3d", "computer", later); !errors.Is(err, ErrNoWatch) {
		t.Fatalf("deleting it twice = %v", err)
	}
}

func TestTwoWatchesCannotShareAName(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := st.SaveWatch(aWatch("0a1b2c3d", "Review my PRs", ""), "computer", now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveWatch(aWatch("11111111", "review my prs", ""), "computer", now); err == nil {
		t.Fatal("a second watch took the first one's name")
	}
	stepless := aWatch("22222222", "Other", "")
	stepless.Steps = nil
	if _, err := st.SaveWatch(stepless, "computer", now); err == nil {
		t.Fatal("a watch with no steps was kept")
	}
}
