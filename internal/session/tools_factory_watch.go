package session

// THE CHAT'S DOOR ONTO THE FACTORY'S WATCHES.
//
// A watch (internal/factory/watch) is a standing request said in words: "review
// PRs on evolve-storefront that list me as reviewer, and post the findings on
// their lines". `factory_watch` keeps, changes, pauses and removes them.
//
// THE PERSON'S YES COMES BEFORE THE SAVE. The tool's description tells the
// model to show the whole watch and ask before `save`, and a save answers the
// watch as kept so the model can read it back. What a watch files waits for
// its start rule, and nothing it files leaves this computer until the person
// approves that job, so a watch saved by mistake costs a deletion, never a
// post.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Agent-Field/codeaf/internal/exec/bare"
	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/route"
	"github.com/Agent-Field/codeaf/internal/factory/watch"
)

// WatchDoor is the factory's watches as a conversation reaches them.
type WatchDoor interface {
	Watches(ctx context.Context) ([]watch.Watch, error)
	// SaveWatch keeps w, new or changed by its id, and answers what was kept.
	SaveWatch(ctx context.Context, w watch.Watch) (watch.Watch, error)
	DeleteWatch(ctx context.Context, id string) error
	// BitbucketRepos are the repositories the factory watches as Bitbucket's,
	// the only ones a Bitbucket watch may read.
	BitbucketRepos(ctx context.Context) ([]string, error)
}

func (c Config) mayFactoryWatch() bool { return !c.readingTask() && c.Watches != nil }

func init() { glossField["factory_watch"] = "name" }

var factoryWatchDescription = "Keep the Factory's watches: standing requests that read a source, file a Factory job for each match, run the steps the person chose, and on the person's approval publish the way they chose. " +
	"Use it when the person asks the Factory to keep doing something about work that will arrive: \"review PRs on api that list me as reviewer\", \"check every PR into release for missing migrations and comment\". " +
	"SOURCE: bitbucket-pulls, the open pull requests of repositories the Factory watches as Bitbucket's (list shows them). One job is filed per pull request per head commit, so a push files a new one. " +
	"FILTER (all given must hold): reviewer \"me\" (the connected account is a requested reviewer); authors (display names or \"me\"); target_branches; text (part of the title or description); drafts (file drafts too). " +
	"STEPS: one to " + fmt.Sprint(watch.StepsMost) + " stage sentences run in order, each `name: what it does` (`critique: review the change at its head commit against our conventions`); proof is added after them. " +
	"INSTRUCTIONS open every job's request: how the person wants it done, in their words. " +
	"START: backlog (default: jobs wait for the person to start them), ask (each asks to start), auto (each starts within the Factory's spending limits). " +
	"PUBLISH, on the person's approval of each job at this computer: line-comments (each finding posted on its file and line of the pull request, the finding and a general fix, nothing else), comment (the steps' report as one comment), or nothing (read the report in the Factory). A watch never pushes to a pull request. " +
	"BEFORE `save`, show the person the whole watch (name, source, repos, filter, steps, instructions, start, publish) and ask; save only on their yes. " +
	"CHANGE: `save` with an id changes only the fields you send. MANAGE: `list`; `pause`, `resume` and `delete` take an id. Jobs a watch already filed keep what it decided for them."

func factoryWatchSchemaJSON() string {
	sources := make([]string, len(watch.Sources))
	for i, s := range watch.Sources {
		sources[i] = `"` + string(s) + `"`
	}
	return `{"type":"object","properties":{` +
		`"op":{"type":"string","enum":["save","list","pause","resume","delete"]},` +
		`"id":{"type":"string","description":"Which watch, from list. Leave out to make a new one."},` +
		`"name":{"type":"string","description":"A few words, at most ` + fmt.Sprint(watch.NameMost) + ` characters; job titles start with it."},` +
		`"words":{"type":"string","description":"The person's own sentence, verbatim."},` +
		`"source":{"type":"string","enum":[` + strings.Join(sources, ",") + `]},` +
		`"repos":{"type":"array","items":{"type":"string"},"description":"workspace/name of each repository it reads."},` +
		`"filter":{"type":"object","properties":{` +
		`"reviewer":{"type":"string","enum":["me"]},` +
		`"authors":{"type":"array","items":{"type":"string"}},` +
		`"target_branches":{"type":"array","items":{"type":"string"}},` +
		`"text":{"type":"array","items":{"type":"string"}},` +
		`"drafts":{"type":"boolean"}},"additionalProperties":false},` +
		`"steps":{"type":"array","items":{"type":"string"},"description":"Stage sentences, in order: name: what it does."},` +
		`"instructions":{"type":"string"},` +
		`"start":{"type":"string","enum":["backlog","ask","auto"]},` +
		`"publish":{"type":"string","enum":["` + factory.PublishLineComments + `","` + factory.PublishComment + `","` + factory.PublishNothing + `"]}` +
		`},"required":["op"],"additionalProperties":false}`
}

type factoryWatchArgs struct {
	Op           string        `json:"op"`
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Words        string        `json:"words"`
	Source       string        `json:"source"`
	Repos        []string      `json:"repos"`
	Filter       *watch.Filter `json:"filter"`
	Steps        []string      `json:"steps"`
	Instructions *string       `json:"instructions"`
	Start        string        `json:"start"`
	Publish      string        `json:"publish"`
}

func (a *Agent) factoryWatchTool() bare.Tool {
	return bare.Tool{
		Name:        "factory_watch",
		Description: factoryWatchDescription,
		Schema:      json.RawMessage(factoryWatchSchemaJSON()),
		Execute: func(ctx context.Context, raw json.RawMessage) (string, bool, error) {
			var in factoryWatchArgs
			if err := decodeToolArguments(raw, &in); err != nil {
				return rejectToolArguments(ctx, "Invalid arguments: "+err.Error()), true, nil
			}
			text, err := a.factoryWatch(ctx, in)
			if err != nil {
				return "nothing was changed: " + oneLine(err.Error()), true, nil
			}
			return text, false, nil
		},
	}
}

func (a *Agent) factoryWatch(ctx context.Context, in factoryWatchArgs) (string, error) {
	door := a.config.Watches
	all, err := door.Watches(ctx)
	if err != nil {
		return "", err
	}
	if in.Op == "list" {
		return watchList(ctx, door, all), nil
	}
	id := strings.ToLower(strings.TrimSpace(in.ID))
	var kept *watch.Watch
	for i := range all {
		if all[i].ID == id {
			kept = &all[i]
		}
	}
	if in.Op != "save" || id != "" {
		if id == "" {
			return "", fmt.Errorf("%s needs the watch's id, from list", in.Op)
		}
		if kept == nil {
			return "", fmt.Errorf("there is no watch %s; list shows the ids", id)
		}
	}
	switch in.Op {
	case "delete":
		if err := door.DeleteWatch(ctx, id); err != nil {
			return "", err
		}
		return fmt.Sprintf("deleted watch %s (%s). Jobs it filed keep what it decided for them.", id, kept.Name), nil
	case "pause", "resume":
		w := *kept
		w.Paused = in.Op == "pause"
		saved, err := door.SaveWatch(ctx, w)
		if err != nil {
			return "", err
		}
		return in.Op + "d · " + watchLine(saved), nil
	case "save":
		w := watch.Watch{ID: watch.NewID(), Source: watch.SourceBitbucketPulls}
		if kept != nil {
			w = *kept
		}
		mergeWatch(&w, in)
		if err := a.checkWatchRepos(ctx, w); err != nil {
			return "", err
		}
		saved, err := door.SaveWatch(ctx, w)
		if err != nil {
			return "", err
		}
		verb := "saved"
		if kept != nil {
			verb = "changed"
		}
		return verb + " · " + watchLine(saved) + "\n" + watchStartWords(saved), nil
	}
	return "", errors.New("op must be save, list, pause, resume or delete")
}

// mergeWatch puts what the call sent over w: a field left out keeps what w
// had, so a change names only what changes.
func mergeWatch(w *watch.Watch, in factoryWatchArgs) {
	if s := strings.TrimSpace(in.Name); s != "" {
		w.Name = s
	}
	if s := strings.TrimSpace(in.Words); s != "" {
		w.Words = s
	}
	if s := strings.TrimSpace(in.Source); s != "" {
		w.Source = watch.Source(s)
	}
	if in.Repos != nil {
		w.Repos = in.Repos
	}
	if in.Filter != nil {
		w.Filter = *in.Filter
	}
	if in.Steps != nil {
		w.Steps = in.Steps
	}
	if in.Instructions != nil {
		w.Instructions = *in.Instructions
	}
	if s := strings.TrimSpace(in.Start); s != "" {
		w.Start = route.Start(s)
	}
	if s := strings.TrimSpace(in.Publish); s != "" {
		w.Publish = s
	}
}

// checkWatchRepos refuses a Bitbucket watch over a repository the factory
// does not watch as Bitbucket's: it would read nothing there, ever.
func (a *Agent) checkWatchRepos(ctx context.Context, w watch.Watch) error {
	if w.Source != watch.SourceBitbucketPulls {
		return nil
	}
	have, err := a.config.Watches.BitbucketRepos(ctx)
	if err != nil {
		return err
	}
	for _, r := range w.Repos {
		found := false
		for _, h := range have {
			if strings.EqualFold(strings.TrimSpace(r), h) {
				found = true
			}
		}
		if !found {
			if len(have) == 0 {
				return fmt.Errorf("the Factory watches no Bitbucket repository; turn one on in the Factory's Repositories first")
			}
			return fmt.Errorf("the Factory does not watch %s as a Bitbucket repository; it watches %s", r, strings.Join(have, ", "))
		}
	}
	return nil
}

// watchLine is one watch as the model reads it back.
func watchLine(w watch.Watch) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s · %s · %s on %s", w.ID, w.Name, w.Source, strings.Join(w.Repos, ", "))
	var filter []string
	if w.Filter.Reviewer != "" {
		filter = append(filter, "reviewer "+w.Filter.Reviewer)
	}
	if len(w.Filter.Authors) > 0 {
		filter = append(filter, "authors "+strings.Join(w.Filter.Authors, ", "))
	}
	if len(w.Filter.TargetBranches) > 0 {
		filter = append(filter, "into "+strings.Join(w.Filter.TargetBranches, ", "))
	}
	if len(w.Filter.Text) > 0 {
		filter = append(filter, "text "+strings.Join(w.Filter.Text, ", "))
	}
	if w.Filter.Drafts {
		filter = append(filter, "drafts too")
	}
	if len(filter) > 0 {
		b.WriteString(" · " + strings.Join(filter, "; "))
	}
	fmt.Fprintf(&b, " · steps: %s, then proof · start %s · publish %s", strings.Join(w.Steps, " | "), w.Start, w.Publish)
	if w.Instructions != "" {
		b.WriteString(" · instructions: " + oneLine(w.Instructions))
	}
	if w.Paused {
		b.WriteString(" · paused")
	}
	return b.String()
}

func watchStartWords(w watch.Watch) string {
	switch w.Start {
	case route.StartAsk:
		return "Its jobs ask to start. Nothing is posted until the person approves each job at this computer."
	case route.StartAuto:
		return "Its jobs start by themselves within the Factory's spending limits. Nothing is posted until the person approves each job at this computer."
	}
	return "Its jobs wait in Backlog for the person to start them. Nothing is posted until the person approves each job at this computer."
}

func watchList(ctx context.Context, door WatchDoor, all []watch.Watch) string {
	var lines []string
	for _, w := range all {
		lines = append(lines, watchLine(w))
	}
	repos, err := door.BitbucketRepos(ctx)
	tail := "Bitbucket repositories the Factory watches: " + strings.Join(repos, ", ")
	if err != nil || len(repos) == 0 {
		tail = "The Factory watches no Bitbucket repository."
	}
	if len(lines) == 0 {
		return "no watches.\n" + tail
	}
	return strings.Join(lines, "\n") + "\n" + tail
}
