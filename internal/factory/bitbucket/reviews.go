package bitbucket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Agent-Field/codeaf/internal/factory"
)

// OpenPulls are the open pull requests of workspace/slug, every page of them;
// with reviewer (a Bitbucket account UUID, braces included) only those that
// name that account among their reviewers. Bitbucket is asked for exactly
// those, and each answer is checked again here, so a server that ignored the
// filter files no job the watch did not ask for.
func (c *Client) OpenPulls(ctx context.Context, workspace, slug, reviewer string) ([]Pull, error) {
	q := url.Values{}
	q.Set("state", "OPEN")
	if reviewer != "" {
		q.Set("q", `reviewers.uuid="`+bbqlQuote(reviewer)+`"`)
	}
	var out []Pull
	err := c.pages(ctx, repoPath(workspace, slug)+"/pullrequests?"+q.Encode(), func(raw json.RawMessage) error {
		var p pullJSON
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		pull := p.pull()
		if pull.State == "OPEN" && (reviewer == "" || slices.Contains(pull.Reviewers, reviewer)) {
			out = append(out, pull)
		}
		return nil
	})
	return out, err
}

// LineComment is a review comment on one line of a pull request's change:
// Path is the file, relative to the repository, and Line the line of the
// file as the pull request leaves it.
type LineComment struct {
	Path string
	Line int
	Text string
}

// ReviewComment posts c on pull request id, on its file and line, the way a
// person's review comment sits there.
func (c *Client) ReviewComment(ctx context.Context, workspace, slug string, id int, comment LineComment) (Comment, error) {
	var raw struct {
		ID    int   `json:"id"`
		Links links `json:"links"`
	}
	in := map[string]any{
		"content": map[string]any{"raw": comment.Text},
		"inline":  map[string]any{"path": comment.Path, "to": comment.Line},
	}
	if err := c.call(ctx, http.MethodPost, pullPath(workspace, slug, id)+"/comments", in, &raw); err != nil {
		return Comment{}, err
	}
	return Comment{ID: raw.ID, URL: raw.Links.HTML.Href}, nil
}

// reviewCommenter is the part of [Client] a review publish needs beyond
// [API]; a fake that lacks it cannot post a review.
type reviewCommenter interface {
	ReviewComment(ctx context.Context, workspace, slug string, id int, comment LineComment) (Comment, error)
}

// PostReview posts a watch job's comments on the pull request it is about,
// each on its file and line ([factory.ReviewTarget]), and answers the pull
// request's address. Each comment is the finding's own words and nothing
// else: no marker, no heading, no sign-off. A line Bitbucket refuses to
// anchor (one the change does not show, say) is posted on the pull request
// itself as "path:line: text", so one finding cannot stop the rest half
// posted. beforeWrite runs once before anything is sent.
func (s *Source) PostReview(ctx context.Context, it factory.Item, comments []factory.ReviewComment, beforeWrite func(context.Context) error) (string, error) {
	if err := factory.CheckPersonStop(it); err != nil {
		return "", err
	}
	pull, ok := factory.ReviewTarget(it)
	if !ok {
		return "", fmt.Errorf("%s is not about a Bitbucket pull request", it.Ref())
	}
	repo, number := pull.Repo, pull.Number
	if !s.watching(repo) {
		return "", fmt.Errorf("bitbucket writes only to a watched repository, and %s is not one: %w", repo, factory.ErrReadOnly)
	}
	poster, ok := s.api.(reviewCommenter)
	if !ok {
		return "", errors.New("this Bitbucket connection cannot post review comments")
	}
	ws, slug, _ := strings.Cut(repo, "/")
	if beforeWrite != nil {
		if err := beforeWrite(ctx); err != nil {
			return "", err
		}
	}
	// Once the first comment is sent the rest follow even if Stop is
	// pressed, so a review is never left half posted by a cancel.
	ctx = context.WithoutCancel(ctx)
	for i, c := range comments {
		text := factory.PublicText(c.Text)
		_, err := poster.ReviewComment(ctx, ws, slug, number, LineComment{Path: c.Path, Line: c.Line, Text: text})
		var refused *APIError
		if errors.As(err, &refused) && refused.StatusCode == http.StatusBadRequest {
			_, err = s.api.Comment(ctx, ws, slug, number, fmt.Sprintf("%s:%d: %s", c.Path, c.Line, text))
		}
		if err != nil {
			return "", fmt.Errorf("posted %d of %d review comments on pull request #%d: %w", i, len(comments), number, err)
		}
	}
	return pullPage(it, pull), nil
}

// PostReport posts a watch job's report on the pull request it is about, as
// one comment in the report's own words, and answers the comment's address.
func (s *Source) PostReport(ctx context.Context, it factory.Item, text string, beforeWrite func(context.Context) error) (string, error) {
	if err := factory.CheckPersonStop(it); err != nil {
		return "", err
	}
	pull, ok := factory.ReviewTarget(it)
	if !ok {
		return "", fmt.Errorf("%s is not about a Bitbucket pull request", it.Ref())
	}
	if !s.watching(pull.Repo) {
		return "", fmt.Errorf("bitbucket writes only to a watched repository, and %s is not one: %w", pull.Repo, factory.ErrReadOnly)
	}
	text = strings.TrimSpace(factory.PublicText(text))
	if text == "" {
		return "", errors.New("the report has no words to post")
	}
	if beforeWrite != nil {
		if err := beforeWrite(ctx); err != nil {
			return "", err
		}
	}
	ws, slug, _ := strings.Cut(pull.Repo, "/")
	c, err := s.api.Comment(context.WithoutCancel(ctx), ws, slug, pull.Number, text)
	if err != nil {
		return "", err
	}
	if c.URL != "" {
		return c.URL, nil
	}
	return pullPage(it, pull), nil
}

// pullPage is the pull request's page: the one it was filed with, else the
// address Bitbucket gives every pull request.
func pullPage(it factory.Item, pull factory.PullTarget) string {
	for _, url := range []string{pull.URL, it.URL} {
		if url = strings.TrimSpace(url); url != "" {
			return url
		}
	}
	return "https://bitbucket.org/" + pull.Repo + "/pull-requests/" + strconv.Itoa(pull.Number)
}
