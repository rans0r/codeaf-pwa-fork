package serve_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/api"
	"github.com/Agent-Field/codeaf/internal/factory/run"
	"github.com/Agent-Field/codeaf/internal/factory/serve"
)

// personalWithoutGitHub is a Personal factory on this computer that never
// connected GitHub: its seam has no forge, so the person has no forge handle.
func personalWithoutGitHub(t *testing.T) *v2Jobs {
	t.Helper()
	f := newV2Jobs(t)
	f.h.Close()
	f.seam.GitHub = nil
	f.cfg.Mode, f.cfg.LoopbackTrust, f.cfg.AccessToken = api.FactorySolo, nil, config.AccessToken
	f.h = serve.New(f.seam, f.cfg)
	t.Cleanup(func() { f.h.Close() })
	return f
}

func (f *v2Jobs) landedForApproval(t *testing.T, repo string) factory.Item {
	t.Helper()
	return f.create(t, factory.Item{Repo: repo, Autonomy: factory.AutonomyManual, State: factory.StateLanded, HeadCommit: approvedHead,
		Proof:  []factory.Claim{{Text: "true passes", OK: true}},
		Stream: &factory.Stream{Log: []factory.LogLine{{Text: "branch: factory/1-tidy"}}}})
}

// A MANUAL FOLDER JOB IS APPROVED FROM THIS COMPUTER WITH GITHUB DISCONNECTED
// (review of live round 4): the person on this computer has no forge handle,
// and the record refused an approval without one, so the job held at its proof
// gate forever. The approval is recorded under the reserved local name, which
// is never a forge identity, and the job finishes on its local branch. Only
// that one approval is widened to the local name: a job on a repository still
// needs a forge handle, and a caller from another machine is still refused.
func TestAManualFolderJobIsApprovedOnThisComputerWithoutGitHub(t *testing.T) {
	f := personalWithoutGitHub(t)
	dir := t.TempDir()
	it := f.landedForApproval(t, dir)
	if w := keyedRequest(f.h, fmt.Sprintf("/v1/jobs/%d/approve", it.ID), `{"commit":"`+approvedHead+`"}`, "approve-folder"); w.Code != 200 {
		t.Fatalf("approve = %d %s", w.Code, w.Body)
	}
	f.clock.Add(int64(factory.ApprovalUndo))
	checkJSON(t, verbRequest(f.h, "GET", "/v1/queue", ""), 200)
	done, err := f.st.Get(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != factory.StateShipped || done.PullRequest != nil || done.Publishing {
		t.Fatalf("approved folder job = state %q pr %+v publishing %v", done.State, done.PullRequest, done.Publishing)
	}
	trailer, err := f.rec.Trailer(context.Background(), it.ID)
	if err != nil || !run.LocalApproval(trailer) || strings.Contains(trailer, "@") {
		t.Fatalf("approval receipt = %q, %v; want it marked as this computer's, naming no forge login", trailer, err)
	}

	repoJob := f.landedForApproval(t, "acme/api")
	if w := keyedRequest(f.h, fmt.Sprintf("/v1/jobs/%d/approve", repoJob.ID), `{"commit":"`+approvedHead+`"}`, "approve-repo"); w.Code == 200 {
		t.Fatalf("a repository job was approved with no forge handle: %s", w.Body)
	}
	if got, _ := f.st.Get(repoJob.ID); got.State != factory.StateLanded {
		t.Fatalf("repository job = %q, want it still waiting", got.State)
	}

	far := f.landedForApproval(t, t.TempDir())
	r := keyedRequestFrom(f.h, "192.0.2.1:1234", fmt.Sprintf("/v1/jobs/%d/approve", far.ID), `{"commit":"`+approvedHead+`"}`, "approve-far")
	if r.Code == 200 {
		t.Fatalf("a caller on another machine approved a folder job: %s", r.Body)
	}
	if got, _ := f.st.Get(far.ID); got.State != factory.StateLanded {
		t.Fatalf("folder job approved from another machine = %q, want it still waiting", got.State)
	}
}

// THIS COMPUTER IS WHERE THE REQUEST COMES FROM, NOT WHO HOLDS THE TOKEN. An
// operator on another machine holding the factory's own token is still not
// the person at this computer, and approves no folder job as them.
func TestOnlyThisComputerApprovesAFolderJobsProofWithoutGitHub(t *testing.T) {
	f := personalWithoutGitHub(t)
	far := f.landedForApproval(t, t.TempDir())
	r := keyedRequestFrom(f.h, "192.0.2.1:1234", fmt.Sprintf("/v1/jobs/%d/approve", far.ID), `{"commit":"`+approvedHead+`"}`, "approve-token", "Bearer "+config.AccessToken)
	if r.Code == 200 {
		t.Fatalf("a remote operator with the floor token approved a folder job as this computer: %s", r.Body)
	}
	if got, _ := f.st.Get(far.ID); got.State != factory.StateLanded || got.Approval != nil && got.Approval.State != "waiting" {
		t.Fatalf("folder job after a remote operator's approve = %q %+v, want it still waiting", got.State, got.Approval)
	}
	start := f.create(t, factory.Item{Repo: t.TempDir(), Autonomy: factory.AutonomyManual, State: factory.StateNeedsYou, QKind: factory.QKindAskFirst, AskedFirstReason: "label: risky", Question: "start it?"})
	if w := keyedRequestFrom(f.h, "192.0.2.1:1234", fmt.Sprintf("/v1/jobs/%d/approve", start.ID), `{}`, "approve-start-far", "Bearer "+config.AccessToken); w.Code == 200 {
		t.Fatalf("a remote operator approved a folder job's start as this computer: %s", w.Body)
	}
}

// EVERY GATE OF A FOLDER JOB IS THE PERSON AT THIS COMPUTER'S TO PASS. With
// GitHub not connected a folder job held to ask before it starts, or at an
// approve step for its plan, used to wait for a forge login nobody here had,
// so a Personal factory without GitHub could start no job that asked. Such an
// approval publishes nothing; it is recorded as this computer's, never a
// login's. A repository job still needs a forge login.
func TestAFolderJobsStartAndPlanAreApprovedOnThisComputerWithoutGitHub(t *testing.T) {
	f := personalWithoutGitHub(t)
	for _, c := range []struct {
		name string
		it   factory.Item
	}{
		{"start", factory.Item{Repo: t.TempDir(), Autonomy: factory.AutonomyManual, State: factory.StateNeedsYou, QKind: factory.QKindAskFirst, AskedFirstReason: "label: risky", Question: "start it?"}},
		{"plan", factory.Item{Repo: t.TempDir(), Autonomy: factory.AutonomyManual, State: factory.StateNeedsYou, QKind: factory.QKindApprove, Question: "accept the plan?"}},
	} {
		job := f.create(t, c.it)
		if w := keyedRequest(f.h, fmt.Sprintf("/v1/jobs/%d/approve", job.ID), `{}`, "approve-"+c.name); w.Code != 200 {
			t.Fatalf("%s approve = %d %s", c.name, w.Code, w.Body)
		}
		got, err := f.st.Get(job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Approval == nil || !got.Approval.Local || got.Approval.DecidedBy != factory.LocalRunnerHandle {
			t.Fatalf("%s approval = %+v, want it this computer's", c.name, got.Approval)
		}
		f.clock.Add(int64(factory.ApprovalUndo))
		checkJSON(t, verbRequest(f.h, "GET", "/v1/queue", ""), 200)
		if got, _ = f.st.Get(job.ID); got.State == factory.StateNeedsYou {
			t.Fatalf("%s approval did not take: state %q approval %+v", c.name, got.State, got.Approval)
		}
		trailer, err := f.rec.Trailer(context.Background(), job.ID)
		if err != nil || !run.LocalApproval(trailer) {
			t.Fatalf("%s receipt = %q, %v; want this computer's", c.name, trailer, err)
		}
	}
	repo := f.create(t, factory.Item{Repo: "acme/api", Autonomy: factory.AutonomyManual, State: factory.StateNeedsYou, QKind: factory.QKindApprove, Question: "accept the plan?"})
	if w := keyedRequest(f.h, fmt.Sprintf("/v1/jobs/%d/approve", repo.ID), `{}`, "approve-repo-plan"); w.Code == 200 {
		t.Fatalf("a repository job's plan was approved with no forge login: %s", w.Body)
	}
}

// A folder job made with GitHub not connected starts when the person at this
// computer presses Run or Start now; neither asks for a forge login.
func TestAFolderJobStartsWithoutGitHub(t *testing.T) {
	for _, verb := range []string{"run", "start_now"} {
		f := personalWithoutGitHub(t)
		job := f.create(t, factory.Item{Repo: t.TempDir(), Title: "Tidy the readme", State: factory.StateNew})
		if w := keyedRequest(f.h, fmt.Sprintf("/v1/jobs/%d/%s", job.ID, verb), `{}`, verb); w.Code/100 != 2 {
			t.Fatalf("%s = %d %s", verb, w.Code, w.Body)
		}
	}
}

// A JOB ON A REPOSITORY WATCHED AS BITBUCKET'S IS APPROVED FROM THIS
// COMPUTER: Bitbucket gives the factory no identity to approve under, so the
// person at this computer approves, as for a folder. A caller on another
// machine is still refused.
func TestABitbucketRepositoryJobIsApprovedOnThisComputer(t *testing.T) {
	f := personalWithoutGitHub(t)
	if err := f.st.SetRepos([]string{"team/api"}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRepoForges(map[string]string{"team/api": factory.ForgeBitbucket}); err != nil {
		t.Fatal(err)
	}
	it := f.landedForApproval(t, "team/api")
	if w := keyedRequest(f.h, fmt.Sprintf("/v1/jobs/%d/approve", it.ID), `{"commit":"`+approvedHead+`"}`, "approve-bitbucket"); w.Code != 200 {
		t.Fatalf("approve = %d %s", w.Code, w.Body)
	}
	approved, err := f.st.Get(it.ID)
	if err != nil || approved.Approval == nil || !approved.Approval.Local {
		t.Fatalf("approval = %+v, %v; want this computer's", approved.Approval, err)
	}
	far := f.landedForApproval(t, "team/api")
	if r := keyedRequestFrom(f.h, "192.0.2.1:1234", fmt.Sprintf("/v1/jobs/%d/approve", far.ID), `{"commit":"`+approvedHead+`"}`, "approve-far"); r.Code == 200 {
		t.Fatalf("a caller on another machine approved a Bitbucket repository job: %s", r.Body)
	}
}

// A BITBUCKET FOLDER JOB'S PROOF IS STILL THIS COMPUTER'S TO APPROVE ONCE ITS
// PULL REQUEST IS OPEN: a repair or mark-ready asks again, and with no forge
// login here nobody else could pass it.
func TestABitbucketFolderJobWithAPullRequestIsApprovedOnThisComputer(t *testing.T) {
	f := personalWithoutGitHub(t)
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://bitbucket.org/acme/widget.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	it := f.create(t, factory.Item{Repo: dir, Autonomy: factory.AutonomyManual, State: factory.StateLanded, HeadCommit: approvedHead,
		PullRequest: &factory.PullRequest{Number: 7, URL: "https://bitbucket.org/acme/widget/pull-requests/7", State: factory.PROpen},
		Proof:       []factory.Claim{{Text: "true passes", OK: true}},
		Stream:      &factory.Stream{Log: []factory.LogLine{{Text: "branch: factory/1-tidy"}}}})
	if w := keyedRequest(f.h, fmt.Sprintf("/v1/jobs/%d/approve", it.ID), `{"commit":"`+approvedHead+`"}`, "approve-bb-pr"); w.Code != 200 {
		t.Fatalf("approve = %d %s, want this computer to approve the Bitbucket folder job", w.Code, w.Body)
	}
}

// THE APP OFFERS APPROVE WHERE THE APPROVAL WOULD BE TAKEN. A Personal factory
// that connected Bitbucket and never GitHub has no forge login, and a job's
// read offered approve only to a login, so a Bitbucket job held at its plan
// showed Reject and no way forward although this computer's approval was
// accepted (live round, security scan job). A read from another machine still
// offers nothing, and a GitHub repository job still needs a login.
func TestTheAppOffersApproveOnABitbucketJobWithoutGitHub(t *testing.T) {
	f := personalWithoutGitHub(t)
	if err := f.st.SetRepos([]string{"team/api", "acme/web"}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRepoForges(map[string]string{"team/api": factory.ForgeBitbucket}); err != nil {
		t.Fatal(err)
	}
	plan := func(repo string) factory.Item {
		return f.create(t, factory.Item{Repo: repo, Autonomy: factory.AutonomyManual, State: factory.StateNeedsYou, QKind: factory.QKindApprove, Question: "plan is ready · continue, or send it back?"})
	}
	canApprove := func(w *httptest.ResponseRecorder) bool {
		t.Helper()
		var body struct {
			ID  string `json:"id"`
			Can struct {
				Approve bool `json:"approve"`
			} `json:"can"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.ID == "" {
			t.Fatalf("job read = %d %s (%v)", w.Code, w.Body, err)
		}
		return body.Can.Approve
	}
	bitbucket, github := plan("team/api"), plan("acme/web")
	if !canApprove(verbRequest(f.h, "GET", fmt.Sprintf("/v1/jobs/%d", bitbucket.ID), "")) {
		t.Fatal("a Bitbucket job at its plan offers no approve to this computer")
	}
	if canApprove(verbRequest(f.h, "GET", fmt.Sprintf("/v1/jobs/%d", github.ID), "")) {
		t.Fatal("a GitHub repository job offers approve with no forge login")
	}
	far := httptest.NewRequest("GET", fmt.Sprintf("/v1/jobs/%d", bitbucket.ID), nil)
	far.RemoteAddr = "192.0.2.1:1234"
	far.Header.Set("Authorization", "Bearer "+config.AccessToken)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, far)
	if w.Code == 200 && canApprove(w) {
		t.Fatal("a read from another machine offers approve as this computer")
	}
}
