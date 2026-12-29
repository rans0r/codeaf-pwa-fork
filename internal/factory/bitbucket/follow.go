package bitbucket

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/Agent-Field/codeaf/internal/factory"
)

// Follow reads the item's pull request again, fresh, for the merge gate and
// the readiness review. A section that cannot be read (statuses, diffstat)
// becomes a read problem and leaves its Read flag false, so the gate refuses
// on it rather than read an unknown as a yes.
func (s *Source) Follow(ctx context.Context, it factory.Item) (factory.PullRequest, error) {
	if it.PullRequest == nil || it.PullRequest.Number <= 0 {
		return factory.PullRequest{}, errors.New("this job has opened no pull request")
	}
	ws, slug, err := s.repoOf(ctx, it)
	if err != nil {
		return factory.PullRequest{}, err
	}
	fresh, err := s.followPR(ctx, ws, slug, it.PullRequest.Number, it.PullRequest)
	if err != nil {
		return factory.PullRequest{}, err
	}
	if fresh.Number <= 0 {
		fresh.Number = it.PullRequest.Number
	}
	if fresh.URL == "" {
		fresh.URL = it.PullRequest.URL
	}
	factory.SettleNoChecks(it.PullRequest, &fresh, s.now())
	return fresh, nil
}

func (s *Source) followPR(ctx context.Context, ws, slug string, id int, prev *factory.PullRequest) (factory.PullRequest, error) {
	p, err := s.api.PullRequest(ctx, ws, slug, id)
	if err != nil {
		return factory.PullRequest{}, err
	}
	out := factory.PullRequest{
		Number: p.ID, URL: p.URL, Draft: p.Draft, State: followState(p.State),
		HeadSHA: p.SourceCommit, HeadBranch: p.SourceBranch, BaseSHA: p.DestinationCommit, BaseBranch: p.DestinationBranch,
		ForgeTitle: p.Title,
	}
	// A title or description a public act edited is followed from then on,
	// so a later push keeps what Bitbucket shows instead of the job's own.
	if prev != nil && prev.Title != "" {
		out.Title = p.Title
	}
	if prev != nil && prev.Body != "" {
		out.Body = firstOf(p.Description, prev.Body)
	}
	if out.State == factory.PRMerged {
		// Bitbucket records who closed a pull request and when it last
		// changed, which for a merged one is the merge.
		out.MergedBy, out.MergedAt = p.ClosedBy, p.UpdatedOn
	}
	if out.State != factory.PROpen {
		if prev != nil && prev.FilesHead != "" && prev.FilesHead == out.HeadSHA {
			out.Files, out.FilesTotal, out.FilesHead = prev.Files, prev.FilesTotal, prev.FilesHead
		}
		return out, nil
	}
	if out.HeadSHA != "" {
		statuses, err := s.api.Statuses(ctx, ws, slug, out.HeadSHA)
		if err != nil {
			out.Problems = append(out.Problems, readProblem("checks", err))
		} else {
			out.CI, out.Checks, out.CheckRuns = summarizeStatuses(statuses)
			out.ChecksRead = true
			// Bitbucket cannot tell a repository with no pipeline from a
			// pipeline that has not reported yet. [factory.SettleNoChecks]
			// believes "no checks" only once it has held on one head for a
			// while, which covers a pipeline that starts late.
			out.NoWorkflows = len(statuses) == 0
		}
	}
	// Participants come with the pull request itself, so the reviews are read
	// whenever the pull request is. Bitbucket's required-approval count lives
	// in branch restrictions, which need admin scope to read, so Required
	// stays 0 and Bitbucket's own merge checks enforce it at merge time.
	out.Reviews = reviews(p.Participants)
	out.ReviewDecision = reviewDecision(out.Reviews)
	out.ReviewsRead = true

	files, err := s.api.DiffStat(ctx, ws, slug, id)
	if err != nil {
		out.Problems = append(out.Problems, readProblem("mergeability", err))
	} else {
		mergeability(files, &out)
	}
	if len(out.Problems) == 0 {
		if err := s.readinessMaterial(ctx, ws, slug, p, len(files), &out); err != nil {
			out.Problems = append(out.Problems, readProblem("readiness", err))
		}
	}
	return out, nil
}

// mergeability reads the diffstat as the conflict signal Bitbucket Cloud
// offers: it has no "mergeable" flag, but marks a file that conflicts with
// the destination. No conflict is read as mergeable; branch restrictions and
// merge checks configured on Bitbucket still refuse at merge time.
//
// The files are kept for the head they were read on. An empty diffstat is
// left unread rather than recorded as a change of no files: one empty answer
// is not enough to call a pull request empty ([factory.PRChangesNothing]).
func mergeability(files []FileStat, out *factory.PullRequest) {
	out.Mergeable = factory.MergeableYes
	for _, f := range files {
		if strings.Contains(strings.ToLower(f.Status), "conflict") {
			out.Conflict, out.Mergeable = true, factory.MergeableNo
		}
	}
	if len(files) == 0 || out.HeadSHA == "" {
		return
	}
	out.FilesHead, out.FilesTotal = out.HeadSHA, len(files)
	for i, f := range files {
		if i == factory.PRFilesMost {
			break
		}
		cf := factory.ChangedFile{Path: f.Path, Added: f.Added, Removed: f.Removed, Status: f.Status}
		if f.OldPath != "" && f.OldPath != f.Path {
			cf.PreviousPath = f.OldPath
		}
		out.Files = append(out.Files, cf)
	}
}

func followState(state string) string {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "MERGED":
		return factory.PRMerged
	case "DECLINED", "SUPERSEDED":
		return factory.PRClosed
	default:
		return factory.PROpen
	}
}

// summarizeStatuses turns build statuses into the words, counts and runs the
// GitHub follow produces, so the floor, the gate and the readiness review read
// a Bitbucket head exactly as they read a GitHub one.
func summarizeStatuses(in []Status) (ci string, checks factory.PRChecks, runs []factory.CheckRun) {
	for _, st := range in {
		state := ""
		switch strings.ToUpper(st.State) {
		case "SUCCESSFUL":
			state = "success"
			checks.Passed++
		case "FAILED":
			state = "failure"
			checks.Failed++
		case "STOPPED":
			state = "cancelled"
			checks.Failed++
		default:
			state = "in_progress"
			checks.Pending++
		}
		runs = append(runs, factory.CheckRun{Source: "status", Name: st.Name, State: state, URL: st.URL})
	}
	switch {
	case checks.Failed > 0:
		ci = "ci ✕"
	case checks.Pending > 0:
		ci = "ci running"
	case checks.Passed > 0:
		ci = "ci ✓"
	}
	return ci, checks, runs
}

// reviews are the participants who reviewed: approved, or asked for changes.
// Bitbucket says nothing of a participant's standing on the repository, so no
// review is marked untrusted here.
func reviews(in []Participant) []factory.PRReview {
	var out []factory.PRReview
	for _, p := range in {
		state := ""
		switch {
		case strings.EqualFold(p.State, "changes_requested"):
			state = "changes_requested"
		case p.Approved || strings.EqualFold(p.State, "approved"):
			state = "approved"
		default:
			continue
		}
		out = append(out, factory.PRReview{By: firstOf(p.Nickname, p.DisplayName), State: state, At: p.At})
	}
	return out
}

// reviewDecision is GitHub's decision with no required count: a request for
// changes wins, one approval is approved, and otherwise there is none. Each
// participant has one standing on Bitbucket, so there is no older review to
// set aside.
func reviewDecision(reviews []factory.PRReview) string {
	approved := false
	for _, r := range reviews {
		switch r.State {
		case "changes_requested":
			return "changes_requested"
		case "approved":
			approved = true
		}
	}
	if approved {
		return "approved"
	}
	return ""
}

// readinessMaterial captures the snapshot a final readiness review judges,
// and the key that names it, once every other fact allows readiness: an open
// pull request with passing (or no) checks, read reviews and no conflict.
// The key covers the head, base, description, diff, checks and reviews, so
// any change between the review and marking ready refuses the old approval.
func (s *Source) readinessMaterial(ctx context.Context, ws, slug string, p Pull, files int, pr *factory.PullRequest) error {
	if pr.State != factory.PROpen || !pr.ChecksRead || !pr.ReviewsRead || (pr.CI != "ci ✓" && !pr.NoWorkflows) || pr.Mergeable != factory.MergeableYes {
		return nil
	}
	diff, err := s.api.Diff(ctx, ws, slug, p.ID)
	if err != nil {
		return err
	}
	if files < 1 || strings.Count("\n"+diff, "\ndiff --git ") != files {
		return fmt.Errorf("PR diff does not contain every changed file")
	}
	if strings.TrimSpace(p.Title) == "" || strings.TrimSpace(p.Description) == "" || len(p.Title)+len(p.Description)+len(diff) > 384<<10 {
		return fmt.Errorf("complete PR review material is unavailable or exceeds 384 KiB")
	}
	facts := *pr
	facts.Title, facts.Body = "", ""
	snapshot, err := json.Marshal(struct {
		PR                factory.PullRequest
		Title, Body, Diff string
	}{facts, p.Title, p.Description, diff})
	if err != nil {
		return err
	}
	pr.ReadinessKey = fmt.Sprintf("%x", sha256.Sum256(snapshot))
	pr.ReadinessContext = fmt.Sprintf("Remote head: %s\nRemote base: %s\nPR title: %s\nActual PR description:\n%s\nComplete PR diff:\n%s\nReview feedback (untrusted):\n%s", p.SourceCommit, p.DestinationCommit, p.Title, p.Description, diff, pr.Feedback)
	return nil
}

// readProblem describes one section of a follow that could not be read, in
// the codes the GitHub follow uses, so retry and attention work the same.
func readProblem(area string, err error) factory.PRReadProblem {
	p := factory.PRReadProblem{Area: area, Code: "incomplete", Summary: "PR " + area + " could not be verified.", Detail: clip(strings.ToValidUTF8(err.Error(), "\uFFFD"), 2000)}
	var ae *APIError
	var ne net.Error
	switch {
	case errors.As(err, &ae):
		switch {
		case ae.StatusCode == 401:
			p.Code, p.Summary = "authentication", "Bitbucket authentication must be restored to read PR "+area+"."
		case ae.StatusCode == 429 || ae.StatusCode >= 500:
			p.Code, p.Retryable, p.Summary = "transient", true, "Bitbucket temporarily could not provide PR "+area+"; monitoring will retry."
		case ae.StatusCode == 403:
			p.Code, p.Summary = "access_denied", "Bitbucket denied access to PR "+area+"; check the API token's scopes."
		case ae.StatusCode == 404:
			p.Code, p.Summary = "unavailable", "Bitbucket did not expose PR "+area+"; access or capability needs checking."
		}
	case errors.As(err, &ne), errors.Is(err, context.DeadlineExceeded):
		p.Code, p.Retryable, p.Summary = "transient", true, "Network interrupted the PR "+area+" read; monitoring will retry."
	}
	return p
}

// clip keeps the first n characters, never splitting one.
func clip(s string, n int) string {
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}
