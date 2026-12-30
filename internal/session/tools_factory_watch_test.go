package session

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/route"
	"github.com/Agent-Field/codeaf/internal/factory/watch"
)

// fakeWatchDoor keeps watches in memory, cleaned as the store cleans them.
type fakeWatchDoor struct {
	kept  []watch.Watch
	repos []string
}

func (d *fakeWatchDoor) Watches(context.Context) ([]watch.Watch, error) {
	return append([]watch.Watch(nil), d.kept...), nil
}

func (d *fakeWatchDoor) SaveWatch(_ context.Context, w watch.Watch) (watch.Watch, error) {
	w, err := watch.Clean(w)
	if err != nil {
		return w, err
	}
	for i := range d.kept {
		if d.kept[i].ID == w.ID {
			d.kept[i] = w
			return w, nil
		}
	}
	d.kept = append(d.kept, w)
	return w, nil
}

func (d *fakeWatchDoor) DeleteWatch(_ context.Context, id string) error {
	for i := range d.kept {
		if d.kept[i].ID == id {
			d.kept = append(d.kept[:i], d.kept[i+1:]...)
		}
	}
	return nil
}

func (d *fakeWatchDoor) BitbucketRepos(context.Context) ([]string, error) { return d.repos, nil }

func callWatch(t *testing.T, a *Agent, args string) (string, bool) {
	t.Helper()
	tool, ok := toolNamed(a.belt(), "factory_watch")
	if !ok {
		t.Fatal("factory_watch is not on the belt")
	}
	text, isErr, err := tool.Execute(context.Background(), json.RawMessage(args))
	if err != nil {
		t.Fatal(err)
	}
	return text, isErr
}

// A WATCH IS SAID IN WORDS AND KEPT AS SAID: a save makes one over a
// repository the Factory watches, a save with its id changes only what it
// names, and pause and delete take the id list gives.
func TestTheChatKeepsAWatchAsThePersonSaidIt(t *testing.T) {
	door := &fakeWatchDoor{repos: []string{"blueskytp/evolve-storefront"}}
	a, _ := newTestAgent(t, &scriptedCompleter{}, func(c *Config) { c.Watches = door })

	text, isErr := callWatch(t, a, `{"op":"save","name":"Review my PRs","words":"review PRs that list me as reviewer","source":"bitbucket-pulls",
		"repos":["blueskytp/evolve-storefront"],"filter":{"reviewer":"me"},"steps":["critique: review the change at its head commit"],"publish":"line-comments"}`)
	if isErr || len(door.kept) != 1 || !strings.HasPrefix(text, "saved · "+door.kept[0].ID+" · Review my PRs") || !strings.Contains(text, "wait in Backlog") {
		t.Fatalf("save = %q (error %v), kept %+v", text, isErr, door.kept)
	}
	id := door.kept[0].ID
	text, isErr = callWatch(t, a, `{"op":"save","id":"`+id+`","start":"ask","steps":["critique: review it","security: look for leaked secrets"]}`)
	w := door.kept[0]
	if isErr || w.Start != route.StartAsk || len(w.Steps) != 2 || w.Filter.Reviewer != watch.Me || w.Publish != factory.PublishLineComments || !strings.HasPrefix(text, "changed · ") {
		t.Fatalf("change = %q, kept %+v", text, w)
	}
	if text, _ := callWatch(t, a, `{"op":"pause","id":"`+id+`"}`); !door.kept[0].Paused || !strings.HasPrefix(text, "paused · ") {
		t.Fatalf("pause = %q", text)
	}
	if text, _ := callWatch(t, a, `{"op":"list"}`); !strings.Contains(text, id+" · Review my PRs") || !strings.Contains(text, "· paused") || !strings.Contains(text, "blueskytp/evolve-storefront") {
		t.Fatalf("list = %q", text)
	}
	if text, isErr := callWatch(t, a, `{"op":"delete"}`); !isErr || !strings.Contains(text, "needs the watch's id") {
		t.Fatalf("delete without id = %q", text)
	}
	if _, isErr := callWatch(t, a, `{"op":"delete","id":"`+id+`"}`); isErr || len(door.kept) != 0 {
		t.Fatalf("delete left %+v", door.kept)
	}
}

// A WATCH THAT COULD NEVER FILE ANYTHING IS REFUSED, in words the model can
// carry back: a repository the Factory does not watch, or steps the recipe
// reader cannot read.
func TestAWatchThatCannotWorkIsRefusedBeforeItIsKept(t *testing.T) {
	door := &fakeWatchDoor{repos: []string{"team/api"}}
	a, _ := newTestAgent(t, &scriptedCompleter{}, func(c *Config) { c.Watches = door })
	text, isErr := callWatch(t, a, `{"op":"save","name":"x","repos":["team/web"],"steps":["critique: review it"],"publish":"comment"}`)
	if !isErr || !strings.Contains(text, "does not watch team/web") || !strings.Contains(text, "team/api") {
		t.Fatalf("unwatched repo = %q", text)
	}
	text, isErr = callWatch(t, a, `{"op":"save","name":"x","repos":["team/api"],"steps":[],"publish":"comment"}`)
	if !isErr || !strings.Contains(text, "at least one step") || len(door.kept) != 0 {
		t.Fatalf("no steps = %q, kept %+v", text, door.kept)
	}
}

func TestFactoryWatchIsOffTheBeltWithoutADoor(t *testing.T) {
	a, _ := newTestAgent(t, &scriptedCompleter{}, nil)
	if _, ok := toolNamed(a.belt(), "factory_watch"); ok {
		t.Fatal("factory_watch is on a belt with no factory behind it")
	}
	if !json.Valid([]byte(factoryWatchSchemaJSON())) {
		t.Fatal("the schema is not JSON")
	}
}
