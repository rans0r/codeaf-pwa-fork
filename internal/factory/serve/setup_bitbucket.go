package serve

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/api"
	factorybitbucket "github.com/Agent-Field/codeaf/internal/factory/bitbucket"
	"github.com/Agent-Field/codeaf/internal/redact"
)

// Bitbucket in setup: its repositories are offered beside GitHub's, and a
// Bitbucket account alone passes the step the desktop calls GitHub.
//
// THE DESKTOP'S NAMES STAY. The step is "github" on the wire and in the
// desktop, which this repository cannot change, so a Bitbucket account fills
// the same block (connected, handle) and the step's label still says GitHub.

// bytesPerMB turns a size Bitbucket gives in bytes into the megabytes setup
// shows.
const bytesPerMB = 1 << 20

// setupBitbucket is the Bitbucket connection's client, or nil when there is
// none. Only a solo factory reads it: the connection is the person's own,
// kept on this computer.
func (h *Handler) setupBitbucket(ctx context.Context) *factorybitbucket.Client {
	if h.mode() != api.FactorySolo || h.config.Bitbucket == nil {
		return nil
	}
	signed := h.config.Bitbucket(ctx)
	if signed == nil {
		return nil
	}
	return factorybitbucket.Over(signed)
}

// setupOnBitbucket is a setup row whose repository is on Bitbucket.
func setupOnBitbucket(r api.SetupRepo) bool { return r.Forge == factory.ForgeBitbucket }

// discoverBitbucket adds the Bitbucket repositories to setup's list, after
// whatever GitHub gave. A name GitHub already offered is not offered twice:
// the factory names a repository `owner/name`, and two of one name would be
// one repository to every part of it.
//
// WITH NO GITHUB, THE BITBUCKET ACCOUNT IS THE CONNECTION: the step moves on
// to Repositories by itself, since its only button connects GitHub.
func (h *Handler) discoverBitbucket(ctx context.Context, out *setupState, githubConnected bool) error {
	client := h.setupBitbucket(ctx)
	if client == nil {
		return nil
	}
	repos, err := client.Repositories(ctx)
	if err != nil {
		if githubConnected {
			words := "Bitbucket: " + redact.Secrets(err.Error())
			out.View.GitHub.Error = &words
			return nil
		}
		return err
	}
	watched, err := h.config.Store.Repos()
	if err != nil {
		return err
	}
	dirs, err := h.config.Store.Checkouts()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	taken := map[string]bool{}
	for _, r := range out.View.Repos {
		taken[strings.ToLower(r.ID)] = true
	}
	for _, r := range repos {
		key := strings.ToLower(r.FullName)
		if !factory.RepoName(r.FullName) || taken[key] {
			continue
		}
		taken[key] = true
		row := api.SetupRepo{
			ID: r.FullName, FullName: r.FullName, Forge: factory.ForgeBitbucket,
			// Setup reads no Bitbucket issues: none are counted, and none
			// is the exact count of what it will read.
			OpenIssuesExact:   true,
			Selected:          slices.ContainsFunc(watched, func(w string) bool { return strings.EqualFold(w, r.FullName) }),
			Read:              "next",
			Clone:             "missing",
			CloneMB:           int((r.SizeBytes + bytesPerMB - 1) / bytesPerMB),
			SuggestedCheckout: filepath.Join(home, "code", strings.ReplaceAll(r.FullName, "/", "-")),
		}
		if dir := dirs[key]; dir != "" {
			row.Checkout = &dir
			row.Clone = "found"
		}
		out.View.Repos = append(out.View.Repos, row)
	}
	if githubConnected {
		return nil
	}
	out.View.GitHub.Connected = true
	out.View.GitHub.Error = nil
	// The account's name is a courtesy: a token without the user scope
	// still lists repositories, and the step says connected without it.
	if me, err := client.Me(ctx); err == nil {
		out.View.GitHub.Handle = factory.NormalizeHandle(me.Nickname)
		out.View.GitHub.Name = me.DisplayName
	}
	out.View.GitHub.VisibleRepos = len(out.View.Repos)
	out.View.GitHub.Organization = commonOwner(out.View.Repos)
	if out.View.State == "github" && !out.StayOnGitHub {
		out.View.State = "repos"
	}
	return nil
}

// bitbucketCheckout says whether remote is repo's origin on Bitbucket.
func bitbucketCheckout(remote, repo string) bool {
	full := factory.BitbucketRemoteName(remote)
	return full != "" && strings.EqualFold(full, repo)
}

// bitbucketListEvery is how long one listing of the Bitbucket repositories
// answers the repositories page, which a window may open again and again.
const bitbucketListEvery = 5 * time.Minute

// bitbucketList is the last listing of the Bitbucket repositories.
type bitbucketList struct {
	mu    sync.Mutex
	at    time.Time
	repos []factorybitbucket.RepositoryInfo
}

// bitbucketRepos is the Bitbucket repositories a person can turn on, read at
// most once per [bitbucketListEvery]. No connection, or a listing Bitbucket
// refused, offers none: the page keeps GitHub's list either way.
func (h *Handler) bitbucketRepos(ctx context.Context) []factorybitbucket.RepositoryInfo {
	client := h.setupBitbucket(ctx)
	if client == nil {
		return nil
	}
	h.bitbucketList.mu.Lock()
	defer h.bitbucketList.mu.Unlock()
	if !h.bitbucketList.at.IsZero() && h.clock().Sub(h.bitbucketList.at) < bitbucketListEvery {
		return h.bitbucketList.repos
	}
	repos, err := client.Repositories(ctx)
	if err != nil {
		return h.bitbucketList.repos
	}
	h.bitbucketList.at, h.bitbucketList.repos = h.clock(), repos
	return repos
}

// withBitbucketRepos adds the Bitbucket repositories to the page's available
// list, after GitHub's and without a name GitHub already gave.
func (h *Handler) withBitbucketRepos(ctx context.Context, available []factory.RepoInfo) []factory.RepoInfo {
	repos := h.bitbucketRepos(ctx)
	if len(repos) == 0 {
		return available
	}
	taken := map[string]bool{}
	for _, r := range available {
		taken[strings.ToLower(r.Full)] = true
	}
	for _, r := range repos {
		key := strings.ToLower(r.FullName)
		if !factory.RepoName(r.FullName) || taken[key] {
			continue
		}
		taken[key] = true
		owner, name, _ := strings.Cut(r.FullName, "/")
		info := factory.RepoInfo{Full: r.FullName, Owner: owner, Name: name, Private: r.Private, Pushed: r.UpdatedOn, Language: r.Language}
		if h.config.Store != nil {
			info.Dir = h.config.Store.CheckoutDir(r.FullName)
		}
		available = append(available, info)
	}
	return available
}

// markBitbucketRepos records as Bitbucket's each of names that the Bitbucket
// listing has and GitHub's does not, BEFORE the watched list naming them is
// saved: a watched repository with no mark is GitHub's, and the GitHub poll
// would ask GitHub about it. It answers the names it newly marked, so a save
// that is then refused can take the marks back ([Handler.unmarkBitbucketRepos]).
func (h *Handler) markBitbucketRepos(ctx context.Context, names []string) ([]string, error) {
	repos := h.bitbucketRepos(ctx)
	if len(repos) == 0 || h.config.Store == nil {
		return nil, nil
	}
	saved, _ := h.config.Store.AvailableRepos()
	github := map[string]bool{}
	for _, r := range saved.Repos {
		github[strings.ToLower(r.Full)] = true
	}
	on := map[string]bool{}
	for _, r := range repos {
		on[strings.ToLower(r.FullName)] = true
	}
	forges := map[string]string{}
	var marked []string
	for _, name := range names {
		key := strings.ToLower(strings.TrimSpace(name))
		if on[key] && !github[key] && factory.RepoName(name) && h.config.Store.RepoForge(name) != factory.ForgeBitbucket {
			forges[name] = factory.ForgeBitbucket
			marked = append(marked, name)
		}
	}
	if len(forges) == 0 {
		return nil, nil
	}
	return marked, h.config.Store.SetRepoForges(forges)
}

// unmarkBitbucketRepos takes back marks a refused save left behind, so a
// repository nobody watches is not remembered as Bitbucket's.
func (h *Handler) unmarkBitbucketRepos(names []string) {
	if len(names) == 0 || h.config.Store == nil {
		return
	}
	forges := map[string]string{}
	for _, name := range names {
		forges[name] = factory.ForgeGitHub
	}
	_ = h.config.Store.SetRepoForges(forges)
}
