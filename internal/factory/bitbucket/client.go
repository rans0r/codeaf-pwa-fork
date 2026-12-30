// Package bitbucket is the factory's Bitbucket Cloud pull-request connector.
// Jobs whose repository lives on bitbucket.org arrive from somewhere else
// (Jira, or a folder on this computer), so [Source] reads nothing: it opens,
// updates, follows, marks ready and merges the pull request a job publishes,
// with the same semantics as the GitHub source.
//
// [Client] is a small typed client for exactly the Bitbucket Cloud REST 2.0
// calls the source makes; [API] is the narrow seam the source depends on.
package bitbucket

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultBase is Bitbucket Cloud's REST 2.0 root.
const DefaultBase = "https://api.bitbucket.org/2.0"

// callTimeout bounds one call when the caller's context has no sooner
// deadline, so a Bitbucket that hangs never holds a follow or a merge.
const callTimeout = 30 * time.Second

// maxBody is the most of one answer the client reads.
const maxBody = 8 << 20

// pagesMost bounds how many pages a paged read follows. A head with more
// statuses or a pull request with more files than this is reported as an
// error rather than judged from a partial read.
const pagesMost = 20

// tokenScopes are the Atlassian API token scopes the connector needs, named in
// the error a refused credential produces so a person knows what to grant.
const tokenScopes = "read:repository:bitbucket, write:repository:bitbucket, read:pullrequest:bitbucket, write:pullrequest:bitbucket, " + workspaceScope + ", " + AccountScope

// AccountScope is the scope that reads whose token it is, which the review
// feed needs to find the pull requests that name that account as reviewer. A
// token without it still connects and opens pull requests.
const AccountScope = "read:user:bitbucket"

// API is what [Source] needs from Bitbucket Cloud. [Client] is the real one;
// a test may fake it.
type API interface {
	Repository(ctx context.Context, workspace, slug string) (Repository, error)
	// OpenPullRequest is the id of the open pull request from branch, 0 when
	// there is none.
	OpenPullRequest(ctx context.Context, workspace, slug, branch string) (int, error)
	// PullRequest reads one pull request, with its commit hashes widened to
	// full hashes.
	PullRequest(ctx context.Context, workspace, slug string, id int) (Pull, error)
	CreatePullRequest(ctx context.Context, workspace, slug string, in NewPull) (Pull, error)
	UpdatePullRequest(ctx context.Context, workspace, slug string, id int, in PullUpdate) (Pull, error)
	// Statuses are the build statuses reported on one commit.
	Statuses(ctx context.Context, workspace, slug, commit string) ([]Status, error)
	DiffStat(ctx context.Context, workspace, slug string, id int) ([]FileStat, error)
	Diff(ctx context.Context, workspace, slug string, id int) (string, error)
	// Merge merges the pull request; strategy "" lets the repository's
	// default apply.
	Merge(ctx context.Context, workspace, slug string, id int, strategy string) (Pull, error)
	Comment(ctx context.Context, workspace, slug string, id int, body string) (Comment, error)
}

// Client calls Bitbucket Cloud as one Atlassian account, with basic auth: the
// account's email and an Atlassian API token. THE TOKEN GOES INTO THE
// AUTHORIZATION HEADER AND NOWHERE ELSE: no error or answer carries it.
type Client struct {
	// Base is the REST root, [DefaultBase] unless a test points it elsewhere.
	Base  string
	Email string
	Token string
	// HTTP is the transport; nil is http.DefaultClient.
	HTTP *http.Client
}

// New is a client for Bitbucket Cloud as email, authenticating with token.
func New(email, token string) *Client {
	return &Client{Base: DefaultBase, Email: email, Token: token}
}

// Over is a client whose every request goes through signed, a client that
// already carries the account (the connection kept in Settings › Connectors,
// internal/connect). It sets no credential of its own, so it holds none to
// scrub from what Bitbucket answers.
func Over(signed *http.Client) *Client {
	return &Client{Base: DefaultBase, HTTP: signed}
}

var _ API = (*Client)(nil)

// User is a Bitbucket account.
type User struct {
	AccountID   string `json:"account_id"`
	Nickname    string `json:"nickname"`
	DisplayName string `json:"display_name"`
	UUID        string `json:"uuid"`
}

// Repository is what the source reads of a repository: the branch a new pull
// request merges into, and its page.
type Repository struct {
	MainBranch string
	URL        string
}

// Pull is a pull request as the source reads it.
type Pull struct {
	ID                int
	Title             string
	Description       string
	State             string // OPEN, MERGED, DECLINED or SUPERSEDED
	Draft             bool
	URL               string
	SourceBranch      string
	SourceCommit      string
	DestinationBranch string
	DestinationCommit string
	Participants      []Participant
	// Reviewers are the requested reviewers' account UUIDs, which an update
	// sends back so it never drops them.
	Reviewers   []string
	MergeCommit string
	ClosedBy    string
	UpdatedOn   time.Time
	// Author is who opened the pull request, by display name, and
	// AuthorNickname by nickname.
	Author, AuthorNickname string
}

// Participant is one person's standing on a pull request. State is
// "approved", "changes_requested" or "".
type Participant struct {
	Nickname    string
	DisplayName string
	Role        string
	Approved    bool
	State       string
	At          time.Time
}

// NewPull is a pull request to open from SourceBranch into
// DestinationBranch.
type NewPull struct {
	Title             string
	Description       string
	SourceBranch      string
	DestinationBranch string
	Draft             bool
}

// PullUpdate is a whole update of a pull request's title and description.
// Bitbucket's update replaces what it is sent, so Reviewers carries the
// current reviewers back, and Draft is nil to leave the draft state alone.
type PullUpdate struct {
	Title       string
	Description string
	Reviewers   []string
	Draft       *bool
}

// Status is one build status on a commit. State is SUCCESSFUL, FAILED,
// INPROGRESS or STOPPED.
type Status struct {
	Key   string
	Name  string
	State string
	URL   string
}

// FileStat is one file of a pull request's diffstat.
type FileStat struct {
	Status  string
	Path    string
	OldPath string
	Added   int
	Removed int
}

// Comment is a posted comment's address.
type Comment struct {
	ID  int
	URL string
}

// APIError is a refusal Bitbucket answered, with its own message and detail.
type APIError struct {
	StatusCode int
	Message    string
	Detail     string
}

func (e *APIError) Error() string {
	var b strings.Builder
	b.WriteString("bitbucket")
	if e.Message != "" {
		b.WriteString(": " + e.Message)
		if e.Detail != "" && e.Detail != e.Message {
			b.WriteString(" (" + e.Detail + ")")
		}
	}
	fmt.Fprintf(&b, " [HTTP %d]", e.StatusCode)
	if e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden {
		b.WriteString(". Check the Bitbucket API token and its scopes: " + tokenScopes + ".")
	}
	return b.String()
}

// Me is the connected account.
func (c *Client) Me(ctx context.Context) (User, error) {
	var u User
	err := c.call(ctx, http.MethodGet, "/user", nil, &u)
	return u, err
}

// Repository reads the repository's main branch and page.
func (c *Client) Repository(ctx context.Context, workspace, slug string) (Repository, error) {
	var r struct {
		MainBranch *struct {
			Name string `json:"name"`
		} `json:"mainbranch"`
		Links links `json:"links"`
	}
	if err := c.call(ctx, http.MethodGet, repoPath(workspace, slug), nil, &r); err != nil {
		return Repository{}, err
	}
	out := Repository{URL: r.Links.HTML.Href}
	if r.MainBranch != nil {
		out.MainBranch = r.MainBranch.Name
	}
	if out.MainBranch == "" {
		return out, fmt.Errorf("bitbucket names no main branch for %s/%s", workspace, slug)
	}
	return out, nil
}

// OpenPullRequest asks for the open pull requests whose source is branch. A
// repository allows one open pull request per source and destination, so the
// first page is enough.
func (c *Client) OpenPullRequest(ctx context.Context, workspace, slug, branch string) (int, error) {
	q := url.Values{}
	q.Set("state", "OPEN")
	q.Set("q", `source.branch.name="`+bbqlQuote(branch)+`"`)
	var page struct {
		Values []pullJSON `json:"values"`
	}
	if err := c.call(ctx, http.MethodGet, repoPath(workspace, slug)+"/pullrequests?"+q.Encode(), nil, &page); err != nil {
		return 0, err
	}
	for _, p := range page.Values {
		if p.Source.Branch.Name == branch && p.ID > 0 {
			return p.ID, nil
		}
	}
	return 0, nil
}

// PullRequest reads one pull request. Bitbucket abbreviates the commit hashes
// in pull-request resources (12 characters), while the factory compares heads
// with the full hash it pushed, so both ends are widened through the commit
// resource; a hash that cannot be widened fails the read rather than leave a
// head nobody can compare.
func (c *Client) PullRequest(ctx context.Context, workspace, slug string, id int) (Pull, error) {
	var raw pullJSON
	if err := c.call(ctx, http.MethodGet, pullPath(workspace, slug, id), nil, &raw); err != nil {
		return Pull{}, err
	}
	p := raw.pull()
	var err error
	if p.SourceCommit, err = c.fullHash(ctx, workspace, slug, p.SourceCommit); err != nil {
		return Pull{}, err
	}
	if p.DestinationCommit, err = c.fullHash(ctx, workspace, slug, p.DestinationCommit); err != nil {
		return Pull{}, err
	}
	return p, nil
}

func (c *Client) fullHash(ctx context.Context, workspace, slug, hash string) (string, error) {
	if hash == "" || len(hash) >= 40 {
		return hash, nil
	}
	var commit struct {
		Hash string `json:"hash"`
	}
	if err := c.call(ctx, http.MethodGet, repoPath(workspace, slug)+"/commit/"+url.PathEscape(hash), nil, &commit); err != nil {
		return "", err
	}
	if !strings.HasPrefix(commit.Hash, hash) {
		return "", fmt.Errorf("bitbucket answered commit %q for %q", commit.Hash, hash)
	}
	return commit.Hash, nil
}

// CreatePullRequest opens a pull request. It never closes the source branch
// on merge: the branch is the job's, and removing it is not this write's to
// decide.
func (c *Client) CreatePullRequest(ctx context.Context, workspace, slug string, in NewPull) (Pull, error) {
	body := map[string]any{
		"title":               in.Title,
		"description":         in.Description,
		"source":              map[string]any{"branch": map[string]any{"name": in.SourceBranch}},
		"destination":         map[string]any{"branch": map[string]any{"name": in.DestinationBranch}},
		"draft":               in.Draft,
		"close_source_branch": false,
	}
	var raw pullJSON
	if err := c.call(ctx, http.MethodPost, repoPath(workspace, slug)+"/pullrequests", body, &raw); err != nil {
		return Pull{}, err
	}
	return raw.pull(), nil
}

// UpdatePullRequest replaces the pull request's title and description and
// sends its reviewers back, so the update leaves them as they were.
func (c *Client) UpdatePullRequest(ctx context.Context, workspace, slug string, id int, in PullUpdate) (Pull, error) {
	reviewers := make([]map[string]string, 0, len(in.Reviewers))
	for _, uuid := range in.Reviewers {
		reviewers = append(reviewers, map[string]string{"uuid": uuid})
	}
	body := map[string]any{"title": in.Title, "description": in.Description, "reviewers": reviewers}
	if in.Draft != nil {
		body["draft"] = *in.Draft
	}
	var raw pullJSON
	if err := c.call(ctx, http.MethodPut, pullPath(workspace, slug, id), body, &raw); err != nil {
		return Pull{}, err
	}
	return raw.pull(), nil
}

// Statuses reads every build status on commit. It reads the commit's own
// statuses rather than the pull request's, which can include statuses of
// commits the branch no longer points at.
func (c *Client) Statuses(ctx context.Context, workspace, slug, commit string) ([]Status, error) {
	type status struct {
		Key   string `json:"key"`
		Name  string `json:"name"`
		State string `json:"state"`
		URL   string `json:"url"`
	}
	var out []Status
	err := c.pages(ctx, repoPath(workspace, slug)+"/commit/"+url.PathEscape(commit)+"/statuses?pagelen=100", func(raw json.RawMessage) error {
		var s status
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		out = append(out, Status{Key: s.Key, Name: firstOf(s.Name, s.Key), State: s.State, URL: s.URL})
		return nil
	})
	return out, err
}

// DiffStat reads every file of the pull request's diffstat.
func (c *Client) DiffStat(ctx context.Context, workspace, slug string, id int) ([]FileStat, error) {
	type side struct {
		Path string `json:"path"`
	}
	type stat struct {
		Status  string `json:"status"`
		Added   int    `json:"lines_added"`
		Removed int    `json:"lines_removed"`
		Old     *side  `json:"old"`
		New     *side  `json:"new"`
	}
	var out []FileStat
	err := c.pages(ctx, pullPath(workspace, slug, id)+"/diffstat?pagelen=100", func(raw json.RawMessage) error {
		var s stat
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		f := FileStat{Status: s.Status, Added: s.Added, Removed: s.Removed}
		if s.Old != nil {
			f.OldPath = s.Old.Path
		}
		if s.New != nil {
			f.Path = s.New.Path
		}
		if f.Path == "" {
			f.Path = f.OldPath
		}
		out = append(out, f)
		return nil
	})
	return out, err
}

// Diff reads the pull request's whole diff as text. Bitbucket answers it by
// redirecting to the repository's diff resource on the same host, which the
// transport follows with the same credentials.
func (c *Client) Diff(ctx context.Context, workspace, slug string, id int) (string, error) {
	var text string
	err := c.call(ctx, http.MethodGet, pullPath(workspace, slug, id)+"/diff", nil, &text)
	return text, err
}

// mergePollEvery and mergeWaitLimit pace the wait for a merge Bitbucket
// carries out in the background. A merge queue can hold one far longer than
// the limit; the follow then reads the pull request merged when it is.
var (
	mergePollEvery = 3 * time.Second
	mergeWaitLimit = 2 * time.Minute
)

// ErrMergePending is a merge Bitbucket accepted and has not finished within
// the wait: it may still land, so it is never reported as done or as refused.
var ErrMergePending = errors.New("bitbucket accepted the merge and has not finished it yet; the pull request is read again until it is merged")

// mergeTask is the merge task-status answer: PENDING until the merge is done,
// then SUCCESS with the merged pull request. A merge that failed is an error.
type mergeTask struct {
	TaskStatus  string    `json:"task_status"`
	MergeResult *pullJSON `json:"merge_result"`
}

// Merge merges the pull request and returns it merged. Bitbucket answers 202,
// with the task-status address in Location, for a merge that outlasts its own
// timeout or joins a merge queue; Merge polls that task rather than report a
// merge that has not happened, since a background merge can still fail.
func (c *Client) Merge(ctx context.Context, workspace, slug string, id int, strategy string) (Pull, error) {
	body := map[string]any{"close_source_branch": false}
	if strategy != "" {
		body["merge_strategy"] = strategy
	}
	var raw pullJSON
	status, header, err := c.exchange(ctx, http.MethodPost, pullPath(workspace, slug, id)+"/merge", body, &raw)
	if err != nil {
		return Pull{}, err
	}
	if status == http.StatusAccepted {
		done, err := c.awaitMerge(ctx, header.Get("Location"))
		if err != nil {
			return Pull{}, err
		}
		raw = *done
	}
	p := raw.pull()
	// The merge has happened; a merge commit that cannot be widened is kept
	// as Bitbucket gave it rather than report a merge that worked as failed.
	if full, err := c.fullHash(ctx, workspace, slug, p.MergeCommit); err == nil {
		p.MergeCommit = full
	}
	return p, nil
}

// awaitMerge polls a merge task until Bitbucket says it succeeded, refuses it,
// or the wait runs out.
func (c *Client) awaitMerge(ctx context.Context, task string) (*pullJSON, error) {
	if task == "" {
		return nil, ErrMergePending
	}
	deadline := time.Now().Add(mergeWaitLimit)
	for {
		var t mergeTask
		if err := c.call(ctx, http.MethodGet, task, nil, &t); err != nil {
			return nil, err
		}
		if strings.EqualFold(t.TaskStatus, "SUCCESS") && t.MergeResult != nil {
			return t.MergeResult, nil
		}
		if time.Now().After(deadline) {
			return nil, ErrMergePending
		}
		select {
		case <-ctx.Done():
			return nil, ErrMergePending
		case <-time.After(mergePollEvery):
		}
	}
}

// Comment posts body as a comment on the pull request.
func (c *Client) Comment(ctx context.Context, workspace, slug string, id int, body string) (Comment, error) {
	var raw struct {
		ID    int   `json:"id"`
		Links links `json:"links"`
	}
	in := map[string]any{"content": map[string]any{"raw": body}}
	if err := c.call(ctx, http.MethodPost, pullPath(workspace, slug, id)+"/comments", in, &raw); err != nil {
		return Comment{}, err
	}
	return Comment{ID: raw.ID, URL: raw.Links.HTML.Href}, nil
}

type links struct {
	HTML struct {
		Href string `json:"href"`
	} `json:"html"`
}

type userJSON struct {
	Nickname    string `json:"nickname"`
	DisplayName string `json:"display_name"`
	UUID        string `json:"uuid"`
}

type endJSON struct {
	Branch struct {
		Name string `json:"name"`
	} `json:"branch"`
	Commit *struct {
		Hash string `json:"hash"`
	} `json:"commit"`
}

type pullJSON struct {
	ID           int     `json:"id"`
	Title        string  `json:"title"`
	Description  string  `json:"description"`
	State        string  `json:"state"`
	Draft        bool    `json:"draft"`
	Links        links   `json:"links"`
	Source       endJSON `json:"source"`
	Destination  endJSON `json:"destination"`
	Participants []struct {
		Role           string    `json:"role"`
		Approved       bool      `json:"approved"`
		State          *string   `json:"state"`
		ParticipatedOn time.Time `json:"participated_on"`
		User           userJSON  `json:"user"`
	} `json:"participants"`
	Reviewers   []userJSON `json:"reviewers"`
	MergeCommit *struct {
		Hash string `json:"hash"`
	} `json:"merge_commit"`
	ClosedBy  *userJSON `json:"closed_by"`
	UpdatedOn time.Time `json:"updated_on"`
	Author    *userJSON `json:"author"`
}

func (r pullJSON) pull() Pull {
	p := Pull{
		ID: r.ID, Title: r.Title, Description: r.Description, State: r.State, Draft: r.Draft, URL: r.Links.HTML.Href,
		SourceBranch: r.Source.Branch.Name, DestinationBranch: r.Destination.Branch.Name, UpdatedOn: r.UpdatedOn,
	}
	if r.Source.Commit != nil {
		p.SourceCommit = r.Source.Commit.Hash
	}
	if r.Destination.Commit != nil {
		p.DestinationCommit = r.Destination.Commit.Hash
	}
	if r.MergeCommit != nil {
		p.MergeCommit = r.MergeCommit.Hash
	}
	if r.ClosedBy != nil {
		p.ClosedBy = firstOf(r.ClosedBy.Nickname, r.ClosedBy.DisplayName)
	}
	if r.Author != nil {
		p.Author, p.AuthorNickname = firstOf(r.Author.DisplayName, r.Author.Nickname), r.Author.Nickname
	}
	for _, u := range r.Reviewers {
		if u.UUID != "" {
			p.Reviewers = append(p.Reviewers, u.UUID)
		}
	}
	for _, x := range r.Participants {
		part := Participant{Nickname: x.User.Nickname, DisplayName: x.User.DisplayName, Role: x.Role, Approved: x.Approved, At: x.ParticipatedOn}
		if x.State != nil {
			part.State = *x.State
		}
		p.Participants = append(p.Participants, part)
	}
	return p
}

func repoPath(workspace, slug string) string {
	return "/repositories/" + url.PathEscape(workspace) + "/" + url.PathEscape(slug)
}

func pullPath(workspace, slug string, id int) string {
	return repoPath(workspace, slug) + "/pullrequests/" + strconv.Itoa(id)
}

// bbqlQuote escapes a value for a double-quoted Bitbucket query string.
func bbqlQuote(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}

func firstOf(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

func (c *Client) base() string {
	if c.Base == "" {
		return DefaultBase
	}
	return strings.TrimRight(c.Base, "/")
}

// pages reads a paged list from first, calling each for every value, and
// follows "next" until Bitbucket gives none. A next page on another host is
// refused: the credentials go only to the configured root.
func (c *Client) pages(ctx context.Context, first string, each func(json.RawMessage) error) error {
	next := first
	for range pagesMost {
		var page struct {
			Values []json.RawMessage `json:"values"`
			Next   string            `json:"next"`
		}
		if err := c.call(ctx, http.MethodGet, next, nil, &page); err != nil {
			return err
		}
		for _, v := range page.Values {
			if err := each(v); err != nil {
				return err
			}
		}
		if page.Next == "" {
			return nil
		}
		if !strings.HasPrefix(page.Next, c.base()+"/") {
			return errors.New("bitbucket answered a next page outside its API")
		}
		next = page.Next
	}
	return fmt.Errorf("bitbucket answered more than %d pages; the list is incomplete", pagesMost)
}

// call sends one request to endpoint (a path under the root, or an absolute
// address under it) and decodes the answer into out: JSON, or the raw text
// when out is a *string.
func (c *Client) call(ctx context.Context, method, endpoint string, in, out any) error {
	_, _, err := c.exchange(ctx, method, endpoint, in, out)
	return err
}

// exchange is call that also returns the answer's status and headers, for the
// few answers whose meaning is carried there (a merge's 202 and Location).
func (c *Client) exchange(ctx context.Context, method, endpoint string, in, out any) (int, http.Header, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, callTimeout)
		defer cancel()
	}
	addr := endpoint
	if !strings.HasPrefix(addr, "http://") && !strings.HasPrefix(addr, "https://") {
		addr = c.base() + endpoint
	}
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, addr, body)
	if err != nil {
		return 0, nil, err
	}
	if c.Token != "" {
		req.SetBasicAuth(c.Email, c.Token)
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, c.scrub(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return 0, nil, c.scrub(err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error struct {
				Message string `json:"message"`
				Detail  string `json:"detail"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return resp.StatusCode, resp.Header, &APIError{StatusCode: resp.StatusCode, Message: c.redact(e.Error.Message), Detail: c.redact(e.Error.Detail)}
	}
	if text, ok := out.(*string); ok {
		*text = string(raw)
		return resp.StatusCode, resp.Header, nil
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return resp.StatusCode, resp.Header, nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return resp.StatusCode, resp.Header, fmt.Errorf("bitbucket answered %s %s with something unreadable: %w", method, req.URL.Path, err)
	}
	return resp.StatusCode, resp.Header, nil
}

// redact keeps the token out of any words Bitbucket echoes back.
func (c *Client) redact(s string) string {
	if c.Token == "" {
		return s
	}
	return strings.ReplaceAll(s, c.Token, "[token]")
}

func (c *Client) scrub(err error) error {
	if c.Token == "" || !strings.Contains(err.Error(), c.Token) {
		return err
	}
	return errors.New(c.redact(err.Error()))
}
