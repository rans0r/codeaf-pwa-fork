package bitbucket

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory"
	forge "github.com/Agent-Field/codeaf/internal/praf/github"
)

// sourceName is the origin this source writes on what it touches.
const sourceName = "bitbucket"

// Source is the factory's Bitbucket Cloud pull-request source. It writes only
// to the repositories it watches, `workspace/slug`.
type Source struct {
	api   API
	repos []string
	now   func() time.Time
}

// NewSource is a source over api that writes to repos.
func NewSource(api API, repos []string) *Source {
	return &Source{api: api, repos: append([]string(nil), repos...), now: time.Now}
}

// Name is "bitbucket".
func (s *Source) Name() string { return sourceName }

// Read reads nothing: a Bitbucket job's work arrives from Jira or a folder,
// never from Bitbucket itself, so there is no "since" to answer.
func (s *Source) Read(ctx context.Context, since string) ([]factory.Item, string, error) {
	return nil, since, nil
}

// Write performs one outward move on one item's pull request: `comment`,
// `pr` (or `open-pr`) and `merge`. Anything else is refused as this source not
// having that verb, and so is an item on a repository nobody watches.
func (s *Source) Write(ctx context.Context, a factory.Action) (factory.Receipt, error) {
	if err := factory.CheckPersonStop(a.Item); err != nil {
		return factory.Receipt{}, err
	}
	a.Body = factory.PublicText(a.Body)
	// The same marker as GitHub's, so the factory's feedback reader knows its
	// own words on any forge and never takes them for a reviewer's.
	if (a.Verb == "comment" || a.Verb == "pr" || a.Verb == "open-pr") && !strings.HasPrefix(a.Body, forge.PublicationMarker) && strings.TrimSpace(a.Body) != "" {
		a.Body = forge.PublicationMarker + "\n" + a.Body
	}
	a.Item.Title = factory.PublicText(a.Item.Title)
	ws, slug, err := s.repoOf(ctx, a.Item)
	if err != nil {
		return factory.Receipt{}, err
	}
	if !s.watching(ws + "/" + slug) {
		return factory.Receipt{}, fmt.Errorf("bitbucket writes only to a watched repository, and %s/%s is not one: %w", ws, slug, factory.ErrReadOnly)
	}
	var r factory.Receipt
	switch a.Verb {
	case "comment":
		r, err = s.comment(ctx, ws, slug, a)
	case "pr", "open-pr":
		r, err = s.openPull(ctx, ws, slug, a)
	case "merge":
		r, err = s.mergePull(ctx, ws, slug, a)
	default:
		return factory.Receipt{}, fmt.Errorf("bitbucket cannot %q: %w", a.Verb, factory.ErrReadOnly)
	}
	if err != nil {
		return factory.Receipt{}, err
	}
	r.At = s.now()
	return r, nil
}

// comment speaks on the job's pull request. A Bitbucket job's own number is
// its Jira ticket's or none, so the pull request is the only place on
// Bitbucket it can be said.
func (s *Source) comment(ctx context.Context, ws, slug string, a factory.Action) (factory.Receipt, error) {
	pr := a.Item.PullRequest
	if pr == nil || pr.Number <= 0 || strings.TrimSpace(a.Body) == "" {
		return factory.Receipt{}, errors.New("a comment needs the job's pull request and some words")
	}
	if a.BeforeWrite != nil {
		if err := a.BeforeWrite(ctx); err != nil {
			return factory.Receipt{}, err
		}
	}
	c, err := s.api.Comment(context.WithoutCancel(ctx), ws, slug, pr.Number, a.Body)
	if err != nil {
		return factory.Receipt{}, err
	}
	return factory.Receipt{URL: c.URL, ID: strconv.Itoa(c.ID), Number: pr.Number}, nil
}

// openPull opens a pull request from the action's branch into the
// repository's main branch, or updates the one already open from that branch,
// so a stage that runs twice never opens two.
func (s *Source) openPull(ctx context.Context, ws, slug string, a factory.Action) (factory.Receipt, error) {
	branch := strings.TrimSpace(a.Branch)
	if branch == "" {
		return factory.Receipt{}, errors.New("a pull request needs a branch")
	}
	title := strings.TrimSpace(a.Item.Title)
	if title == "" {
		title = branch
	}
	id, err := s.api.OpenPullRequest(ctx, ws, slug, branch)
	if err != nil {
		return factory.Receipt{}, err
	}
	if id > 0 {
		// A retry carries the approved proof again; merely answering the old
		// address could leave a different commit's description. The current
		// pull request is read first because Bitbucket's update replaces its
		// reviewers with whatever the update sends.
		current, err := s.api.PullRequest(ctx, ws, slug, id)
		if err != nil {
			return factory.Receipt{}, err
		}
		if a.BeforeWrite != nil {
			if err := a.BeforeWrite(ctx); err != nil {
				return factory.Receipt{}, err
			}
		}
		p, err := s.api.UpdatePullRequest(context.WithoutCancel(ctx), ws, slug, id, PullUpdate{Title: title, Description: a.Body, Reviewers: current.Reviewers})
		if err != nil {
			return factory.Receipt{}, err
		}
		return pullReceipt(p, id, current.URL), nil
	}
	repo, err := s.api.Repository(ctx, ws, slug)
	if err != nil {
		return factory.Receipt{}, err
	}
	if a.BeforeWrite != nil {
		if err := a.BeforeWrite(ctx); err != nil {
			return factory.Receipt{}, err
		}
	}
	p, err := s.api.CreatePullRequest(context.WithoutCancel(ctx), ws, slug, NewPull{Title: title, Description: a.Body, SourceBranch: branch, DestinationBranch: repo.MainBranch, Draft: a.Draft})
	if err != nil {
		return factory.Receipt{}, err
	}
	if p.ID <= 0 || p.URL == "" {
		return factory.Receipt{}, errors.New("bitbucket opened a pull request but did not say which")
	}
	return pullReceipt(p, p.ID, p.URL), nil
}

// pullReceipt names a pull request, falling back to what was known before the
// write when Bitbucket's answer leaves a field out: the runner refuses a
// receipt it cannot name.
func pullReceipt(p Pull, id int, url string) factory.Receipt {
	if p.ID > 0 {
		id = p.ID
	}
	return factory.Receipt{URL: firstOf(p.URL, url), ID: strconv.Itoa(id), Number: id}
}

// mergeStrategies maps the factory's merge methods to Bitbucket's.
// rebase_fast_forward replays the branch's commits onto the base and puts no
// merge commit there, as GitHub's rebase merge does; plain fast_forward would
// fail whenever the base moved after the branch was cut.
var mergeStrategies = map[string]string{
	factory.MergeMethodMerge:  "merge_commit",
	factory.MergeMethodSquash: "squash",
	factory.MergeMethodRebase: "rebase_fast_forward",
}

// mergePull merges the job's pull request at the commit the action names.
// The gate ([factory.MergeGate]) has already passed on fresh facts. Unlike
// GitHub, Bitbucket's merge takes no expected head, so the pull request is
// read again immediately before the merge and refused if its source commit
// is no longer the one named. A push landing between that read and the merge
// is not caught here; Bitbucket's own merge checks and branch restrictions
// are the last word then.
func (s *Source) mergePull(ctx context.Context, ws, slug string, a factory.Action) (factory.Receipt, error) {
	pr := a.Item.PullRequest
	if pr == nil || pr.Number <= 0 {
		return factory.Receipt{}, errors.New("a merge needs the job's pull request")
	}
	if strings.TrimSpace(a.Commit) == "" {
		return factory.Receipt{}, errors.New("a merge needs the exact commit to merge")
	}
	method := strings.TrimSpace(a.Method)
	strategy, ok := mergeStrategies[method]
	if method != "" && !ok {
		return factory.Receipt{}, fmt.Errorf("bitbucket has no merge method %q", method)
	}
	current, err := s.api.PullRequest(ctx, ws, slug, pr.Number)
	if err != nil {
		return factory.Receipt{}, err
	}
	if current.State != "OPEN" {
		return factory.Receipt{}, fmt.Errorf("pull request #%d is no longer open on bitbucket", pr.Number)
	}
	if !sameCommit(current.SourceCommit, a.Commit) {
		return factory.Receipt{}, fmt.Errorf("pull request #%d's head moved to %s since %s was approved; nothing was merged", pr.Number, short(current.SourceCommit), short(a.Commit))
	}
	if a.BeforeWrite != nil {
		if err := a.BeforeWrite(ctx); err != nil {
			return factory.Receipt{}, err
		}
	}
	merged, err := s.api.Merge(context.WithoutCancel(ctx), ws, slug, pr.Number, strategy)
	if err != nil {
		return factory.Receipt{}, err
	}
	return factory.Receipt{URL: firstOf(pr.URL, current.URL, merged.URL), ID: merged.MergeCommit, Number: pr.Number}, nil
}

// sameCommit says a and b name the same commit, either in full or one as an
// abbreviation of the other. Bitbucket abbreviates hashes in pull-request
// resources to 12 characters; an abbreviation shorter than seven characters
// is too ambiguous to count.
func sameCommit(a, b string) bool {
	a, b = strings.ToLower(strings.TrimSpace(a)), strings.ToLower(strings.TrimSpace(b))
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if min(len(a), len(b)) < 7 {
		return false
	}
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

func short(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

// UpdatePRBody updates exactly the job's linked pull request. It never falls
// back to creating another and never changes draft or ready state.
func (s *Source) UpdatePRBody(ctx context.Context, it factory.Item, body string) error {
	if it.PullRequest == nil || it.PullRequest.Number <= 0 {
		return errors.New("no linked PR to update")
	}
	ws, slug, err := s.repoOf(ctx, it)
	if err != nil {
		return err
	}
	current, err := s.api.PullRequest(ctx, ws, slug, it.PullRequest.Number)
	if err != nil {
		return err
	}
	// The same public boundary as Write. A title a public act edited is the
	// pull request's title now, and stays; so does a description one edited,
	// which the proof is not written over.
	title := it.Title
	if it.PullRequest.Title != "" {
		title = it.PullRequest.Title
	}
	description := factory.PublicText(body)
	if it.PullRequest.Body != "" {
		description = current.Description
	}
	_, err = s.api.UpdatePullRequest(ctx, ws, slug, it.PullRequest.Number, PullUpdate{Title: factory.PublicText(title), Description: description, Reviewers: current.Reviewers})
	return err
}

// repoOf is the Bitbucket repository an item's pull request lives on. A
// folder job's is its folder's origin; any other job names it as
// `workspace/slug` in Repo, as Product and Repo, or in its pull request's
// address.
func (s *Source) repoOf(ctx context.Context, it factory.Item) (workspace, slug string, err error) {
	if dir := factory.FolderOf(it); dir != "" {
		full := factory.FolderBitbucket(ctx, dir)
		if full == "" {
			return "", "", fmt.Errorf("the folder %s has no origin on bitbucket.org", dir)
		}
		workspace, slug, _ = strings.Cut(full, "/")
		return workspace, slug, nil
	}
	repo := strings.TrimSpace(it.Repo)
	if product := strings.TrimSpace(it.Product); product != "" && repo != "" && !strings.Contains(repo, "/") {
		return product, repo, nil
	}
	if factory.RepoName(repo) {
		workspace, slug, _ = strings.Cut(repo, "/")
		return workspace, slug, nil
	}
	const mark = "bitbucket.org/"
	if it.PullRequest != nil {
		page := it.PullRequest.URL
		if i := strings.Index(strings.ToLower(page), mark); i >= 0 {
			parts := strings.Split(page[i+len(mark):], "/")
			if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
				return parts[0], parts[1], nil
			}
		}
	}
	return "", "", fmt.Errorf("cannot tell which bitbucket repository %s is on", it.Ref())
}

func (s *Source) watching(full string) bool {
	for _, r := range s.repos {
		if strings.EqualFold(strings.TrimSpace(r), full) {
			return true
		}
	}
	return false
}
