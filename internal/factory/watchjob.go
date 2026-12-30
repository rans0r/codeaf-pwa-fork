package factory

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// ── JOBS A WATCH FILES ─────────────────────────────────────────────────────
//
// A watch (internal/factory/watch) is a person's standing request: read this
// source, file a job for each thing that matches, run these steps on it, and
// on approval publish this way. Each job it files carries a [WatchJob], the
// watch's decision stamped at filing, so the job runs what the watch said even
// if the watch is changed or deleted later.
//
// A watch over pull requests never pushes to the author's branch: its job's
// checkout is left as it is, and its approval posts comments on the pull
// request ([PublishLineComments], [PublishComment]) or nothing at all.

// WatchSourcePrefix fronts every source a watch files under: watch:<id>.
const WatchSourcePrefix = "watch"

// What a watch job's approval publishes.
const (
	// PublishLineComments posts each finding on its file and line of the
	// pull request, as a person's review does.
	PublishLineComments = "line-comments"
	// PublishComment posts the steps' report as one comment on the pull
	// request.
	PublishComment = "comment"
	// PublishNothing finishes the job on approval and posts nothing: the
	// report is read in the factory.
	PublishNothing = "nothing"
)

// WatchJob is what a watch decided for one job it filed.
type WatchJob struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Publish is what approval publishes: [PublishLineComments],
	// [PublishComment] or [PublishNothing].
	Publish string `json:"publish"`
	// Stages are the watch's steps then proof, as they stood at filing.
	Stages []Stage `json:"stages"`
	// Pull is the pull request the job is about, for a watch over pull
	// requests.
	Pull *PullTarget `json:"pull,omitempty"`
}

// PullTarget is one pull request at one head commit.
type PullTarget struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Commit string `json:"commit"`
	URL    string `json:"url,omitempty"`
}

// PullKey is the source id a job about pull request number on repo at commit
// is filed under, so each new head files a new job.
func PullKey(repo string, number int, commit string) string {
	return repo + "#" + strconv.Itoa(number) + "@" + strings.ToLower(commit)
}

// WatchSource is the source a watch files under.
func WatchSource(id string) string { return WatchSourcePrefix + ":" + id }

// ReviewTarget is the pull request a watch job is about, and false for every
// other job.
func ReviewTarget(it Item) (PullTarget, bool) {
	if it.Watch == nil || it.Watch.Pull == nil || it.Watch.Pull.Number <= 0 || it.Watch.Pull.Repo == "" {
		return PullTarget{}, false
	}
	return *it.Watch.Pull, true
}

// ReviewJob says it is a watch job about a pull request.
func ReviewJob(it Item) bool {
	_, ok := ReviewTarget(it)
	return ok
}

// CommentsStage says the step called stage of it reports line comments: any
// step but proof of a watch job that publishes them.
func CommentsStage(it Item, stage string) bool {
	return it.Watch != nil && it.Watch.Publish == PublishLineComments && !strings.EqualFold(strings.TrimSpace(stage), ProofName)
}

// The limits on one review's comments. A comment is a finding stated
// directly, not an essay, and a review is a person's worth of them.
const (
	ReviewCommentsMost     = 50
	ReviewCommentMostRunes = 1000
	ReviewPathMost         = PlanPathMost
)

// ReviewComment is one finding of a review, on one line of one file as the
// pull request leaves it.
type ReviewComment struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// CleanReviewComments is comments as a review may report them: each with a
// repository-relative path, a line from 1 and its text on at most
// [ReviewCommentMostRunes] characters, at most [ReviewCommentsMost] of them.
// It answers why when one does not fit, so the stage can put it right.
func CleanReviewComments(in []ReviewComment) ([]ReviewComment, string) {
	if len(in) > ReviewCommentsMost {
		return nil, "a review reports at most " + strconv.Itoa(ReviewCommentsMost) + " comments"
	}
	out := make([]ReviewComment, 0, len(in))
	for _, c := range in {
		c.Path = strings.TrimPrefix(strings.TrimSpace(c.Path), "./")
		c.Text = strings.TrimSpace(c.Text)
		switch {
		case c.Path == "" || strings.HasPrefix(c.Path, "/") || strings.Contains(c.Path, "..") || len(c.Path) > ReviewPathMost:
			return nil, "every comment needs its file, relative to the repository"
		case c.Line < 1:
			return nil, "every comment needs the line it is on, from 1"
		case c.Text == "" || !utf8.ValidString(c.Text) || utf8.RuneCountInString(c.Text) > ReviewCommentMostRunes:
			return nil, "every comment needs its text, at most " + strconv.Itoa(ReviewCommentMostRunes) + " characters"
		}
		out = append(out, c)
	}
	return out, ""
}

// finishedSteps are each step's last finished round but proof's, in the order
// the steps first ran: what a watch job's approval publishes from.
func finishedSteps(it Item) []*StageResult {
	if it.Stream == nil {
		return nil
	}
	last := map[string]int{}
	var order []string
	for i, ph := range it.Stream.Phases {
		name := strings.ToLower(strings.TrimSpace(ph.Name))
		if name == ProofName || ph.Result == nil || !ph.Result.Done || ph.Result.Checkpoint {
			continue
		}
		if _, seen := last[name]; !seen {
			order = append(order, name)
		}
		last[name] = i
	}
	out := make([]*StageResult, len(order))
	for i, name := range order {
		out[i] = it.Stream.Phases[last[name]].Result
	}
	return out
}

// ReviewCommentsOf is every comment a watch job's finished steps reported
// ([finishedSteps]), the same finding on the same line kept once, at most
// [ReviewCommentsMost].
func ReviewCommentsOf(it Item) []ReviewComment {
	var out []ReviewComment
	seen := map[string]bool{}
	for _, res := range finishedSteps(it) {
		for _, c := range res.Comments {
			key := c.Path + ":" + strconv.Itoa(c.Line) + ":" + c.Text
			if seen[key] || len(out) == ReviewCommentsMost {
				continue
			}
			seen[key] = true
			out = append(out, c)
		}
	}
	return out
}

// WatchReport is what a watch job's finished steps said ([finishedSteps]),
// for a watch that publishes one comment.
func WatchReport(it Item) string {
	var parts []string
	for _, res := range finishedSteps(it) {
		if out := strings.TrimSpace(res.Output); out != "" {
			parts = append(parts, out)
		}
	}
	return strings.Join(parts, "\n\n")
}
