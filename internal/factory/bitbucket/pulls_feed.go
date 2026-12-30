package bitbucket

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/inbox"
	"github.com/Agent-Field/codeaf/internal/factory/watch"
)

// pullsAPI is what [PullsFeed] needs from Bitbucket Cloud.
type pullsAPI interface {
	Me(ctx context.Context) (User, error)
	OpenPulls(ctx context.Context, workspace, slug, reviewer string) ([]Pull, error)
}

// PullsFeed is one watch over Bitbucket pull requests
// ([watch.SourceBitbucketPulls]): it files a job for each open pull request
// on the watch's repositories that its filter holds for, one per head commit,
// so a push files a new job about the new head and the job about the old head
// stays as it was. Whether a job starts is the watch's routing rule's to say.
type PullsFeed struct {
	API   pullsAPI
	Watch watch.Watch
	// Watched says the factory still watches repo as Bitbucket's. A watch
	// never reads a repository the factory stopped watching.
	Watched func(repo string) bool
}

var _ inbox.Feed = (*PullsFeed)(nil)

// Name is the watch's source, watch:<id>.
func (f *PullsFeed) Name() string { return f.Watch.SourceName() }

// Fetch reads the watch's repositories. It cannot say "since", so it answers
// every match and the cursor it was given; [inbox.Add] makes the repeat
// harmless. One repository that cannot be read does not keep the others'
// jobs from being filed.
func (f *PullsFeed) Fetch(ctx context.Context, cursor string) ([]inbox.Entry, string, error) {
	w := f.Watch
	if f.API == nil || w.Paused {
		return nil, cursor, nil
	}
	var me User
	if w.Filter.NeedsMe() {
		var err error
		if me, err = f.API.Me(ctx); err != nil {
			return nil, cursor, fmt.Errorf("could not read whose Bitbucket token this is, which %q needs; the token needs the %s scope: %w", w.Name, AccountScope, err)
		}
		if me.UUID == "" {
			return nil, cursor, errors.New("bitbucket named no account for this token")
		}
	}
	reviewer := ""
	if w.Filter.Reviewer == watch.Me {
		reviewer = me.UUID
	}
	var out []inbox.Entry
	var errs []error
	for _, repo := range w.Repos {
		if f.Watched != nil && !f.Watched(repo) {
			continue
		}
		workspace, slug, _ := strings.Cut(repo, "/")
		pulls, err := f.API.OpenPulls(ctx, workspace, slug, reviewer)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", repo, err))
			continue
		}
		for _, p := range pulls {
			if p.SourceCommit == "" || p.ID <= 0 {
				continue
			}
			seen := watch.Pull{Title: p.Title, Description: p.Description, Author: []string{p.Author, p.AuthorNickname}, TargetBranch: p.DestinationBranch, Draft: p.Draft}
			if !w.Filter.Matches(seen, []string{me.DisplayName, me.Nickname}) {
				continue
			}
			out = append(out, pullEntry(w, repo, p))
		}
	}
	return out, cursor, errors.Join(errs...)
}

// pullEntry is the watch's job about p at its head commit. The body is what
// the steps read: the person's instructions, where the change is and how to
// see it, then the author's own description.
func pullEntry(w watch.Watch, repo string, p Pull) inbox.Entry {
	commit := strings.ToLower(p.SourceCommit)
	var b strings.Builder
	if w.Instructions != "" {
		b.WriteString(w.Instructions + "\n\n")
	}
	fmt.Fprintf(&b, "Pull request #%d on %s at commit %s: %s into %s.\n\n", p.ID, repo, commit, p.SourceBranch, p.DestinationBranch)
	fmt.Fprintf(&b, "See the change with `git fetch origin %s %s` and `git diff origin/%s...%s`. Leave the checkout as it is: nothing is pushed to this pull request.", p.SourceBranch, p.DestinationBranch, p.DestinationBranch, commit)
	switch w.Publish {
	case factory.PublishLineComments:
		b.WriteString("\n\nReport each finding as a comment on its file and line, the line as the file reads at that commit. State the issue and a general fix, and nothing more. Say nothing about what is fine.")
	case factory.PublishComment:
		b.WriteString("\n\nYour report is posted on the pull request as one comment when the person approves it: write it for the author.")
	}
	// Proof checks the claims the steps made before the person approves, so
	// each finding is one: a finding with no claim is never checked.
	b.WriteString("\n\nMake a claim for each finding, its evidence the file and line, or the command and output, that shows it.")
	if d := strings.TrimSpace(p.Description); d != "" {
		b.WriteString("\n\nThe author's description:\n\n" + d)
	}
	body := b.String()
	if r := []rune(body); len(r) > inbox.MaxBody {
		body = string(r[:inbox.MaxBody])
	}
	title := fmt.Sprintf("%s · PR #%d: %s", w.Name, p.ID, p.Title)
	if r := []rune(title); len(r) > inbox.MaxTitle {
		title = string(r[:inbox.MaxTitle])
	}
	return inbox.Entry{
		Source:     w.SourceName(),
		ExternalID: factory.PullKey(repo, p.ID, commit),
		URL:        p.URL,
		Title:      title,
		Body:       body,
		Author:     p.Author,
		Repo:       repo,
		// The author's words are a collaborator's, never the operator's.
		Trust: factory.TierCollab,
		Watch: w.Job(&factory.PullTarget{Repo: repo, Number: p.ID, Commit: commit, URL: p.URL}),
	}
}
