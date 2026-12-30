// Package watch is the factory's watches: a person's standing request to read
// a source, file a job for each thing that matches, run the steps they chose
// on it, and on approval publish the way they chose. A watch is made in words,
// in the chat (`factory_watch`), and kept by the factory's store.
//
// A WATCH DECIDES NOTHING THE FACTORY'S OWN GATES DECIDE. Its jobs are filed
// through the inbox like any outside work; whether one starts is a routing
// rule ([Watch.Rule]) read by the one router; its steps end in proof; and
// nothing leaves this computer until the person approves the job there.
package watch

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/route"
)

// Source is what a watch reads.
type Source string

// SourceBitbucketPulls is the open pull requests of Bitbucket repositories
// the factory watches.
const SourceBitbucketPulls Source = "bitbucket-pulls"

// Sources are every source a watch may read, in the order the tool offers
// them.
var Sources = []Source{SourceBitbucketPulls}

// Me is the filter word for the connected account.
const Me = "me"

// The limits on one watch, quoted by the tool and the manual.
const (
	Most             = 20
	NameMost         = 60
	StepsMost        = factory.StageMost - 1 // proof is always added
	InstructionsMost = 4000
	FilterMost       = 10
)

// Filter is which of the source's items the watch files. Every non-empty
// field must hold; a list holds when any one entry does.
type Filter struct {
	// Reviewer is "me": the connected account is a requested reviewer.
	Reviewer string `json:"reviewer,omitempty"`
	// Authors are who opened it, by display name or nickname, or "me".
	Authors []string `json:"authors,omitempty"`
	// TargetBranches are the branches it merges into.
	TargetBranches []string `json:"target_branches,omitempty"`
	// Text is a case-insensitive part of its title or description.
	Text []string `json:"text,omitempty"`
	// Drafts files draft pull requests too; they are left out otherwise.
	Drafts bool `json:"drafts,omitempty"`
}

// Watch is one standing request.
type Watch struct {
	ID string `json:"id"`
	// Name is a few words, the job's title says which watch filed it.
	Name string `json:"name"`
	// Words are the person's own sentence, kept as they said it.
	Words  string `json:"words,omitempty"`
	Source Source `json:"source"`
	// Repos are the watched repositories it reads, workspace/slug.
	Repos  []string `json:"repos"`
	Filter Filter   `json:"filter"`
	// Steps are stage sentences, as a recipe's: `security: look for
	// injection and secrets`. Proof is added after them.
	Steps []string `json:"steps"`
	// Instructions open every job's request: how the person wants the work
	// done, in their words.
	Instructions string `json:"instructions,omitempty"`
	// Start is what happens to a filed job: backlog (the default), ask or
	// auto, read by the router through [Watch.Rule].
	Start route.Start `json:"start,omitempty"`
	// Publish is what approval publishes ([factory.PublishLineComments],
	// [factory.PublishComment], [factory.PublishNothing]).
	Publish string    `json:"publish"`
	Paused  bool      `json:"paused,omitempty"`
	Made    time.Time `json:"made"`
	Changed time.Time `json:"changed"`
}

// NewID is a fresh watch id: eight lowercase hex characters.
func NewID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// SourceName is the inbox source the watch files under (watch:<id>).
func (w Watch) SourceName() string { return factory.WatchSource(w.ID) }

// publishes are what each source's approval may publish. A pull request is
// the author's: nothing a watch does pushes to it.
var publishes = map[Source][]string{
	SourceBitbucketPulls: {factory.PublishLineComments, factory.PublishComment, factory.PublishNothing},
}

// Clean is w checked and trimmed, or one sentence saying what to put right.
func Clean(w Watch) (Watch, error) {
	w.ID = strings.ToLower(strings.TrimSpace(w.ID))
	if len(w.ID) != 8 || strings.Trim(w.ID, "0123456789abcdef") != "" {
		return w, errors.New("a watch id is eight hex characters")
	}
	w.Name = strings.Join(strings.Fields(w.Name), " ")
	if w.Name == "" || utf8.RuneCountInString(w.Name) > NameMost {
		return w, fmt.Errorf("a watch needs a name of at most %d characters", NameMost)
	}
	w.Words = strings.TrimSpace(w.Words)
	if !slices.Contains(Sources, w.Source) {
		return w, fmt.Errorf("source must be one of %s", joinSources())
	}
	var err error
	if w.Repos, err = cleanList(w.Repos, false); err != nil || len(w.Repos) == 0 {
		return w, errors.New("a watch reads at least one repository, as workspace/name")
	}
	for _, r := range w.Repos {
		if !factory.RepoName(r) {
			return w, fmt.Errorf("%q is not a repository as workspace/name", r)
		}
	}
	f := &w.Filter
	f.Reviewer = strings.ToLower(strings.TrimSpace(f.Reviewer))
	if f.Reviewer != "" && f.Reviewer != Me {
		return w, errors.New(`reviewer can only be "me", the connected account`)
	}
	for _, list := range []*[]string{&f.Authors, &f.TargetBranches, &f.Text} {
		if *list, err = cleanList(*list, true); err != nil {
			return w, err
		}
	}
	if len(w.Steps) == 0 {
		return w, errors.New("a watch runs at least one step")
	}
	if len(w.Steps) > StepsMost {
		return w, fmt.Errorf("a watch runs at most %d steps; proof is added after them", StepsMost)
	}
	seen := map[string]bool{factory.ProofName: true}
	for i, words := range w.Steps {
		st, when, err := factory.StageSentence(strings.TrimSpace(words))
		if err != nil {
			return w, fmt.Errorf("step %d: %w", i+1, err)
		}
		if when != "" {
			return w, fmt.Errorf("step %d: a watch's steps run in the order given, so leave out %q", i+1, when)
		}
		if seen[st.Name] {
			return w, fmt.Errorf("step %d: two steps are named %s; name one with a word and a colon", i+1, st.Name)
		}
		seen[st.Name] = true
		w.Steps[i] = strings.TrimSpace(words)
	}
	w.Instructions = strings.TrimSpace(w.Instructions)
	if utf8.RuneCountInString(w.Instructions) > InstructionsMost {
		return w, fmt.Errorf("instructions are at most %d characters", InstructionsMost)
	}
	switch w.Start = route.Start(strings.ToLower(strings.TrimSpace(string(w.Start)))); w.Start {
	case "":
		w.Start = route.StartBacklog
	case route.StartBacklog, route.StartAsk, route.StartAuto:
	default:
		return w, errors.New("start must be backlog, ask or auto")
	}
	w.Publish = strings.ToLower(strings.TrimSpace(w.Publish))
	if !slices.Contains(publishes[w.Source], w.Publish) {
		return w, fmt.Errorf("a watch over %s publishes %s", w.Source, strings.Join(publishes[w.Source], ", "))
	}
	return w, nil
}

// Stages are the steps a job the watch files runs: its own, then proof.
// Clean has already read every sentence.
func (w Watch) Stages() []factory.Stage {
	out := make([]factory.Stage, 0, len(w.Steps)+1)
	for _, words := range w.Steps {
		out = append(out, factory.ParseStage(words))
	}
	proof, _ := factory.ShippedStage(factory.ProofName)
	return append(out, proof)
}

// Job is the stamp a job the watch files carries, about pull.
func (w Watch) Job(pull *factory.PullTarget) *factory.WatchJob {
	return &factory.WatchJob{ID: w.ID, Name: w.Name, Publish: w.Publish, Stages: w.Stages(), Pull: pull}
}

// RuleName is the name of the routing rule that starts the watch's jobs.
func RuleName(id string) string { return "watch " + id }

// Rule is the routing rule that decides the watch's jobs' start, and false
// for a watch whose jobs wait in Backlog, which needs no rule: a job no rule
// matches waits there.
func (w Watch) Rule() (route.Rule, bool) {
	if w.Start == route.StartBacklog || w.Start == "" {
		return route.Rule{}, false
	}
	return route.Rule{
		Name: RuleName(w.ID),
		When: route.Match{Sources: []string{w.SourceName()}},
		Then: route.Action{Start: w.Start},
	}, true
}

// Pull is what the filter reads of one pull request.
type Pull struct {
	Title, Description string
	Author             []string // display name, nickname
	TargetBranch       string
	Draft              bool
}

// Matches says the filter holds for p, me being the connected account's
// names. Reviewer is asked of the source, which lists only the pull requests
// that request the account.
func (f Filter) Matches(p Pull, me []string) bool {
	if p.Draft && !f.Drafts {
		return false
	}
	if len(f.Authors) > 0 && !slices.ContainsFunc(f.Authors, func(a string) bool {
		names := []string{a}
		if strings.EqualFold(a, Me) {
			names = me
		}
		return slices.ContainsFunc(names, func(n string) bool {
			return slices.ContainsFunc(p.Author, func(have string) bool { return have != "" && strings.EqualFold(have, n) })
		})
	}) {
		return false
	}
	if len(f.TargetBranches) > 0 && !slices.ContainsFunc(f.TargetBranches, func(b string) bool { return b == p.TargetBranch }) {
		return false
	}
	if len(f.Text) > 0 {
		words := strings.ToLower(p.Title + "\n" + p.Description)
		if !slices.ContainsFunc(f.Text, func(t string) bool { return strings.Contains(words, strings.ToLower(t)) }) {
			return false
		}
	}
	return true
}

// NeedsMe says the filter names the connected account, which the source
// must then be able to say.
func (f Filter) NeedsMe() bool {
	return f.Reviewer == Me || slices.ContainsFunc(f.Authors, func(a string) bool { return strings.EqualFold(a, Me) })
}

func cleanList(in []string, capped bool) ([]string, error) {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if capped && len(out) > FilterMost {
		return nil, fmt.Errorf("a filter lists at most %d entries", FilterMost)
	}
	return out, nil
}

func joinSources() string {
	names := make([]string, len(Sources))
	for i, s := range Sources {
		names[i] = string(s)
	}
	return strings.Join(names, ", ")
}
