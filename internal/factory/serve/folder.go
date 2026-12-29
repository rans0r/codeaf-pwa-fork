package serve

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/api"
	factorybitbucket "github.com/Agent-Field/codeaf/internal/factory/bitbucket"
	factorygithub "github.com/Agent-Field/codeaf/internal/factory/github"
	"github.com/Agent-Field/codeaf/internal/factory/run"
	forge "github.com/Agent-Field/codeaf/internal/praf/github"
)

// ── A FOLDER ON THIS COMPUTER (factory/folder.go) ───────────────────────────

// folderDoor says this factory takes a folder on its own computer as a job's
// place: a Personal (solo) factory whose seam can run a job, since a folder
// job is nothing until it runs. An organization's factory never does: its
// server cannot reach a person's laptop, so the door is absent there.
func (h *Handler) folderDoor() bool {
	return h.mode() == api.FactorySolo && h.config.Store != nil && h.seam.Launch != nil
}

// localFolderApprover says the caller approves as the person at this
// computer: a Personal factory with no forge login for them, a folder job or
// a job on a repository watched as Bitbucket's at one of its gates, and a caller that IS on this computer
// ([Handler.onThisComputer]). No agent and no runner is ever this person. An
// approval made this way is recorded as this computer's ([record.ActorComputer]).
//
// The gates are a Manual folder job's PROOF, which lands it on its local
// branch (a folder on Bitbucket publishes, [factory.FolderOnBitbucket]), and
// its start, plan and step approvals, which publish nothing. Without the
// latter a Personal factory with GitHub not connected could start no folder
// job that asked first or held at an approve step.
func (h *Handler) localFolderApprover(r *http.Request, it factory.Item) bool {
	if h.mode() != api.FactorySolo {
		return false
	}
	// A job on Bitbucket, a folder or a repository watched as Bitbucket's, is
	// this computer's to approve at every gate, its proof included and after
	// its pull request opens: Bitbucket gives the factory no identity to
	// approve under, and the approval publishes there.
	bitbucket := h.config.Store != nil && h.config.Store.OnBitbucket(it)
	if factory.FolderOf(it) == "" && !bitbucket {
		return false
	}
	proof := it.State == factory.StateLanded && (bitbucket || factory.FolderWaitsForApproval(it))
	gate := it.State != factory.StateLanded && (it.QKind == factory.QKindAskFirst || it.QKind == factory.QKindApprove)
	if !proof && !gate {
		return false
	}
	if _, agent := agentCallOf(r); agent || r.Context().Value(workerKey{}) != nil {
		return false
	}
	return h.onThisComputer(r)
}

// onThisComputer says the request comes from this computer's person, by where
// it comes from and not only by what it holds: a loopback peer that is the
// app's private listener presenting its host token, or a trusted loopback peer
// presenting no credential at all. The factory's token held on another
// machine is not this computer.
func (h *Handler) onThisComputer(r *http.Request) bool {
	if !loopbackRequest(r) {
		return false
	}
	if h.config.ServedBy == "app" {
		return h.floorToken(bearer(r))
	}
	_, cookieErr := r.Cookie(accessCookieName)
	return bearer(r) == "" && cookieErr != nil && h.loopbackOwner(r)
}

// folderJob turns a new job's folder into its place: the top of the git
// repository the folder is in, written as the job's repository. It refuses,
// in one sentence, a folder on an organization's factory, a folder beside a
// repository, an issue or a workstream (both GitHub's or an organization's),
// and a folder that holds no repository. It answers false once it has
// written the refusal.
func (h *Handler) folderJob(w http.ResponseWriter, r *http.Request, body *api.NewJob) bool {
	if !h.folderDoor() {
		h.fail(w, http.StatusUnprocessableEntity, factory.FolderOnlyPersonalWords)
		return false
	}
	switch {
	case strings.TrimSpace(body.Repo) != "":
		h.fail(w, http.StatusUnprocessableEntity, "say a repository or a folder, not both")
		return false
	case body.Issue:
		h.fail(w, http.StatusUnprocessableEntity, "a job on a folder opens no GitHub issue")
		return false
	case strings.TrimSpace(body.Workstream) != "":
		h.fail(w, http.StatusUnprocessableEntity, factory.FolderOnlyPersonalWords)
		return false
	}
	dir, err := factory.ReadFolder(r.Context(), body.Folder)
	if err != nil {
		h.fail(w, http.StatusUnprocessableEntity, err.Error())
		return false
	}
	body.Repo, body.Folder = dir, ""
	return true
}

// folderGitHub is the GitHub repository a finished folder job could open a
// pull request on right now: its folder's GitHub remote, and only while
// GitHub is connected on this machine; "" otherwise ([factory.FolderNoGitHubWords]).
func (h *Handler) folderGitHub(ctx context.Context, it factory.Item) string {
	dir := factory.FolderOf(it)
	if dir == "" || !h.folderDoor() || h.config.GitHubToken == nil {
		return ""
	}
	gh := factory.FolderGitHub(ctx, dir)
	if gh == "" || strings.TrimSpace(h.config.GitHubToken(ctx)) == "" {
		return ""
	}
	return gh
}

// folderBitbucket is the Bitbucket repository a finished folder job could
// open a pull request on right now: its folder's origin on bitbucket.org, and
// only while the Bitbucket connector is connected here; "" otherwise.
func (h *Handler) folderBitbucket(ctx context.Context, it factory.Item) string {
	dir := factory.FolderOf(it)
	if dir == "" || !h.folderDoor() || h.config.Bitbucket == nil {
		return ""
	}
	bb := factory.FolderBitbucket(ctx, dir)
	if bb == "" || h.config.Bitbucket(ctx) == nil {
		return ""
	}
	return bb
}

// folderCan says on a folder job's read whether "Open a pull request" goes
// now ([factory.FolderPROffered]), on GitHub or on Bitbucket. Only a finished
// folder job without one asks git anything, so a queue of ordinary jobs reads
// nothing more.
func (h *Handler) folderCan(job *api.Job, it factory.Item) {
	if factory.FolderOf(it) == "" || !factory.FolderPROffered(it, "owner/name") {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	job.Can.OpenPR = factory.FolderPROffered(it, h.folderGitHub(ctx, it)) || factory.FolderPROffered(it, h.folderBitbucket(ctx, it))
}

// openFolderPR is POST /v1/jobs/{id}/open_pr, "Open a pull request" on a
// finished folder job: its branch is pushed to the folder's origin, never
// with force and without changing the folder's own checkout or settings, and
// a draft pull request is opened from it into the default branch, its body
// the job's proof. On GitHub the push and the pull request use the person's
// GitHub connection; on Bitbucket the push is the person's own git and the
// pull request the Bitbucket connector's account. The
// job stays done; the pull request is kept on it as a receipt
// ([factory.Item.FolderPR]). PRESSING IT IS THE PERSON'S CONSENT, and it is
// offered only where it can work, so nothing here runs on its own.
func (h *Handler) openFolderPR(w http.ResponseWriter, r *http.Request, it factory.Item) {
	var body struct {
		Expect *api.Expect `json:"expect,omitempty"`
	}
	if !h.decode(w, r, &body, true) || !h.fresh(w, r, it, "open_pr", body.Expect) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	gh := h.folderGitHub(ctx, it)
	bb := ""
	if gh == "" {
		bb = h.folderBitbucket(ctx, it)
	}
	if !factory.FolderPROffered(it, gh) && !factory.FolderPROffered(it, bb) {
		why := "this job has no finished branch to open a pull request from"
		if factory.FolderOf(it) != "" && gh == "" && bb == "" {
			why = factory.FolderNoGitHubWords
		}
		h.refuse(w, http.StatusConflict, why, "conflict", "", nil, factory.JobState(it))
		return
	}
	dir, branch := factory.FolderOf(it), factory.WorkBranch(it)
	forgeItem := it
	var (
		git    run.ExecGit
		source factory.Source
		token  string
	)
	if gh != "" {
		token, _ = h.personGitHubToken(r)
		if token == "" {
			h.fail(w, http.StatusForbidden, "Sign in to GitHub before opening a pull request")
			return
		}
		git = run.ExecGit{Token: func() string { return token }}
		httpClient := h.githubClient()
		source = factorygithub.New(forge.NewClient(token).WithHTTPClient(&httpClient), []string{gh}, h.clock)
		forgeItem.Repo, forgeItem.Product = gh, ""
	} else {
		// THE PERSON'S OWN GIT PUSHES TO BITBUCKET, as from their terminal;
		// the connector's account opens the pull request.
		source = factorybitbucket.NewSource(factorybitbucket.Over(h.config.Bitbucket(ctx)), []string{bb})
	}
	// THE PUSH NAMES BOTH ENDS AND SETS NOTHING: no upstream is recorded in
	// the person's repository, and a remote branch that moved refuses it.
	if out, err := git.RunContext(ctx, dir, "push", "origin", "refs/heads/"+branch+":refs/heads/"+branch); err != nil {
		why := err.Error()
		if strings.TrimSpace(out) != "" {
			why = strings.TrimSpace(out)
		}
		if token != "" {
			why = strings.ReplaceAll(why, token, "…")
		}
		h.fail(w, http.StatusBadGateway, "could not push "+branch+": "+lastLineOf(why))
		return
	}
	rcpt, err := source.Write(ctx, factory.Action{Verb: "pr", Item: forgeItem, Branch: branch, Body: run.PublishBody(it, ""), Draft: true})
	if err != nil {
		h.fail(w, http.StatusBadGateway, "could not open the pull request: "+err.Error())
		return
	}
	pr := factory.PublishedPR{Number: rcpt.Number, URL: rcpt.URL}
	if h.failed(w, h.config.Store.Update(it.ID, func(cur *factory.Item) error {
		cur.FolderPR = &pr
		cur.Note(h.clock(), "Pull request opened from "+branch+": "+pr.URL)
		return nil
	})) {
		return
	}
	h.write(w, http.StatusOK, struct {
		Factory api.Factory         `json:"factory"`
		PR      factory.PublishedPR `json:"pr"`
	}{h.factory, pr})
}

// lastLineOf is the last line of s that says something.
func lastLineOf(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}
