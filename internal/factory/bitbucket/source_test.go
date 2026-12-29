package bitbucket_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/bitbucket"
	forge "github.com/Agent-Field/codeaf/internal/praf/github"
)

func TestSourceNameAndReadReadNothing(t *testing.T) {
	s := bitbucket.NewSource(nil, []string{"acme/widgets"})
	if s.Name() != "bitbucket" {
		t.Fatalf("Name() = %q", s.Name())
	}
	items, next, err := s.Read(context.Background(), "mark-3")
	if err != nil || len(items) != 0 || next != "mark-3" {
		t.Fatalf("Read = %v, %q, %v; want nothing and the same mark", items, next, err)
	}
}

func TestOpenCreatesDraftIntoMainBranchWhenNoneIsOpen(t *testing.T) {
	f := newFake(t)
	f.on("GET", repoPath+"/pullrequests", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") != "OPEN" || q.Get("q") != `source.branch.name="codeaf/job-7"` {
			t.Errorf("open-list query = %v", q)
		}
		reply(w, 200, map[string]any{"values": []any{}})
	})
	f.json("GET", repoPath, 200, map[string]any{"mainbranch": map[string]any{"name": "develop"}})
	f.json("POST", repoPath+"/pullrequests", 201, pullPayload(12, "OPEN", true))

	a := factory.Action{Verb: "open-pr", Item: jobItem(0), Branch: "codeaf/job-7", Body: "Proof of the fix.", Draft: true,
		BeforeWrite: func(context.Context) error { f.mark("before"); return nil }}
	got, err := f.source("Acme/Widgets").Write(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	if got.Number != 12 || got.URL != prURL(12) || got.ID != "12" || got.At.IsZero() {
		t.Fatalf("receipt = %+v", got)
	}
	body := f.body("POST " + repoPath + "/pullrequests")
	if body["title"] != "Fix login" || body["draft"] != true || body["close_source_branch"] != false {
		t.Errorf("create body = %v", body)
	}
	if d, _ := body["description"].(string); d != forge.PublicationMarker+"\nProof of the fix." {
		t.Errorf("description = %q, want the publication marker first", d)
	}
	if src := body["source"].(map[string]any)["branch"].(map[string]any)["name"]; src != "codeaf/job-7" {
		t.Errorf("source branch = %v", src)
	}
	if dst := body["destination"].(map[string]any)["branch"].(map[string]any)["name"]; dst != "develop" {
		t.Errorf("destination branch = %v, want the repository's main branch", dst)
	}
	calls := f.called()
	if index(calls, "before") != index(calls, "POST "+repoPath+"/pullrequests")-1 {
		t.Errorf("BeforeWrite must run immediately before the create: %v", calls)
	}
}

func TestOpenReusesAndUpdatesThePullAlreadyOpenFromTheBranch(t *testing.T) {
	f := newFake(t)
	f.json("GET", repoPath+"/pullrequests", 200, map[string]any{"values": []any{pullPayload(9, "OPEN", true)}})
	f.json("GET", repoPath+"/pullrequests/9", 200, pullPayload(9, "OPEN", true))
	f.commitRoutes()
	f.json("PUT", repoPath+"/pullrequests/9", 200, pullPayload(9, "OPEN", true))

	a := factory.Action{Verb: "pr", Item: jobItem(0), Branch: "codeaf/job-7", Body: "New proof.",
		BeforeWrite: func(context.Context) error { f.mark("before"); return nil }}
	got, err := f.source("acme/widgets").Write(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	if got.Number != 9 || got.URL != prURL(9) {
		t.Fatalf("receipt = %+v", got)
	}
	calls := f.called()
	if anyPrefix(calls, "POST ") {
		t.Fatalf("a branch with an open pull request must not open another: %v", calls)
	}
	if index(calls, "before") != index(calls, "PUT "+repoPath+"/pullrequests/9")-1 {
		t.Errorf("BeforeWrite must run immediately before the update: %v", calls)
	}
	body := f.body("PUT " + repoPath + "/pullrequests/9")
	if body["title"] != "Fix login" || body["description"] != forge.PublicationMarker+"\nNew proof." {
		t.Errorf("update body = %v", body)
	}
	if _, ok := body["draft"]; ok {
		t.Errorf("an update must not change draft state: %v", body)
	}
	if rs, _ := body["reviewers"].([]any); len(rs) != 1 || rs[0].(map[string]any)["uuid"] != "{r-1}" {
		t.Errorf("update must keep the reviewers: %v", body["reviewers"])
	}
}

func TestBeforeWriteErrorAbortsWithNoWrite(t *testing.T) {
	stop := errors.New("publication withdrawn")
	t.Run("create", func(t *testing.T) {
		f := newFake(t)
		f.json("GET", repoPath+"/pullrequests", 200, map[string]any{"values": []any{}})
		f.json("GET", repoPath, 200, map[string]any{"mainbranch": map[string]any{"name": "main"}})
		a := factory.Action{Verb: "open-pr", Item: jobItem(0), Branch: "codeaf/job-7", Body: "x", BeforeWrite: func(context.Context) error { return stop }}
		if _, err := f.source("acme/widgets").Write(context.Background(), a); !errors.Is(err, stop) {
			t.Fatalf("err = %v, want the BeforeWrite error", err)
		}
		if anyPrefix(f.called(), "POST ") {
			t.Fatalf("nothing may be created: %v", f.called())
		}
	})
	t.Run("update", func(t *testing.T) {
		f := newFake(t)
		f.json("GET", repoPath+"/pullrequests", 200, map[string]any{"values": []any{pullPayload(9, "OPEN", true)}})
		f.json("GET", repoPath+"/pullrequests/9", 200, pullPayload(9, "OPEN", true))
		f.commitRoutes()
		a := factory.Action{Verb: "pr", Item: jobItem(0), Branch: "codeaf/job-7", Body: "x", BeforeWrite: func(context.Context) error { return stop }}
		if _, err := f.source("acme/widgets").Write(context.Background(), a); !errors.Is(err, stop) {
			t.Fatalf("err = %v, want the BeforeWrite error", err)
		}
		if anyPrefix(f.called(), "PUT ") {
			t.Fatalf("nothing may be updated: %v", f.called())
		}
	})
	t.Run("comment", func(t *testing.T) {
		f := newFake(t)
		a := factory.Action{Verb: "comment", Item: jobItem(9), Body: "hi", BeforeWrite: func(context.Context) error { return stop }}
		if _, err := f.source("acme/widgets").Write(context.Background(), a); !errors.Is(err, stop) {
			t.Fatalf("err = %v, want the BeforeWrite error", err)
		}
		if len(f.called()) != 0 {
			t.Fatalf("nothing may be sent: %v", f.called())
		}
	})
}

func TestCommentPostsOnTheJobsPullRequest(t *testing.T) {
	f := newFake(t)
	f.json("POST", repoPath+"/pullrequests/9/comments", 201, map[string]any{"id": 555, "links": map[string]any{"html": map[string]any{"href": prURL(9) + "#comment-555"}}})
	got, err := f.source("acme/widgets").Write(context.Background(), factory.Action{Verb: "comment", Item: jobItem(9), Body: "Rebased on main."})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "555" || got.URL != prURL(9)+"#comment-555" || got.Number != 9 {
		t.Fatalf("receipt = %+v", got)
	}
	raw := f.body("POST " + repoPath + "/pullrequests/9/comments")["content"].(map[string]any)["raw"]
	if raw != forge.PublicationMarker+"\nRebased on main." {
		t.Fatalf("comment = %q", raw)
	}
	if _, err := f.source("acme/widgets").Write(context.Background(), factory.Action{Verb: "comment", Item: jobItem(0), Body: "x"}); err == nil {
		t.Fatal("a comment on a job with no pull request must be refused")
	}
}

func TestWriteRefusesAnUnwatchedRepositoryAndUnknownVerbs(t *testing.T) {
	f := newFake(t)
	s := f.source("acme/other")
	for _, verb := range []string{"comment", "pr", "merge"} {
		_, err := s.Write(context.Background(), factory.Action{Verb: verb, Item: jobItem(9), Body: "x", Branch: "b", Commit: headFull})
		if !errors.Is(err, factory.ErrReadOnly) {
			t.Errorf("%s on an unwatched repository: err = %v, want ErrReadOnly", verb, err)
		}
	}
	if _, err := f.source("acme/widgets").Write(context.Background(), factory.Action{Verb: "label", Item: jobItem(9), Labels: []string{"x"}}); !errors.Is(err, factory.ErrReadOnly) {
		t.Errorf("label: err = %v, want ErrReadOnly", err)
	}
	if len(f.called()) != 0 {
		t.Fatalf("a refused write must send nothing: %v", f.called())
	}
}

func TestWriteHonoursAPersonsStop(t *testing.T) {
	f := newFake(t)
	it := jobItem(9)
	factory.MarkPersonStopped(&it)
	if _, err := f.source("acme/widgets").Write(context.Background(), factory.Action{Verb: "comment", Item: it, Body: "x"}); !errors.Is(err, factory.ErrPersonStopped) {
		t.Fatalf("err = %v", err)
	}
}

// followRoutes serves a full open-PR read: the pull request, its commit
// lookups, statuses on the full head, and a diffstat.
func followRoutes(f *fakeBitbucket, pr map[string]any, statuses []any, diffstat []any) {
	f.json("GET", repoPath+"/pullrequests/9", 200, pr)
	f.commitRoutes()
	f.json("GET", repoPath+"/commit/"+headFull+"/statuses", 200, map[string]any{"values": statuses})
	f.json("GET", repoPath+"/pullrequests/9/diffstat", 200, map[string]any{"values": diffstat})
}

func TestFollowMapsTheOpenPullRequest(t *testing.T) {
	f := newFake(t)
	pr := pullPayload(9, "OPEN", true)
	pr["participants"] = []any{
		map[string]any{"role": "REVIEWER", "approved": true, "state": "approved", "user": map[string]any{"nickname": "alice"}, "participated_on": "2026-12-01T09:00:00+00:00"},
		map[string]any{"role": "REVIEWER", "approved": false, "state": "changes_requested", "user": map[string]any{"nickname": "bob"}, "participated_on": "2026-12-01T09:30:00+00:00"},
		map[string]any{"role": "PARTICIPANT", "approved": false, "state": nil, "user": map[string]any{"nickname": "dave"}},
	}
	f.json("GET", repoPath+"/pullrequests/9", 200, pr)
	f.commitRoutes()
	// The statuses arrive over two pages: the source must follow "next".
	f.on("GET", repoPath+"/commit/"+headFull+"/statuses", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			reply(w, 200, map[string]any{"values": []any{map[string]any{"key": "lint", "name": "Lint", "state": "INPROGRESS", "url": "https://ci/2"}}})
			return
		}
		reply(w, 200, map[string]any{
			"values": []any{map[string]any{"key": "build", "name": "Build", "state": "SUCCESSFUL", "url": "https://ci/1"}},
			"next":   f.srv.URL + repoPath + "/commit/" + headFull + "/statuses?page=2",
		})
	})
	f.json("GET", repoPath+"/pullrequests/9/diffstat", 200, map[string]any{"values": []any{
		map[string]any{"status": "modified", "lines_added": 3, "lines_removed": 1, "new": map[string]any{"path": "login.go"}, "old": map[string]any{"path": "login.go"}},
		map[string]any{"status": "merge conflict", "new": map[string]any{"path": "go.mod"}, "old": map[string]any{"path": "go.mod"}},
	}})

	got, err := f.source("acme/widgets").Follow(context.Background(), jobItem(9))
	if err != nil {
		t.Fatal(err)
	}
	if got.State != factory.PROpen || !got.Draft || got.Number != 9 || got.URL != prURL(9) {
		t.Errorf("identity = %+v", got)
	}
	if got.HeadSHA != headFull || got.BaseSHA != baseFull || got.HeadBranch != "codeaf/job-7" || got.BaseBranch != "main" {
		t.Errorf("head/base = %q %q %q %q; want full hashes", got.HeadSHA, got.BaseSHA, got.HeadBranch, got.BaseBranch)
	}
	if !got.ChecksRead || got.CI != "ci running" || got.Checks != (factory.PRChecks{Passed: 1, Pending: 1}) || got.NoWorkflows {
		t.Errorf("checks = read %v %q %+v noWorkflows %v", got.ChecksRead, got.CI, got.Checks, got.NoWorkflows)
	}
	if len(got.CheckRuns) != 2 || got.CheckRuns[0].State != "success" || got.CheckRuns[1].State != "in_progress" || got.CheckRuns[0].Name != "Build" {
		t.Errorf("check runs = %+v", got.CheckRuns)
	}
	if !got.ReviewsRead || got.ReviewDecision != "changes_requested" || len(got.Reviews) != 2 {
		t.Errorf("reviews = read %v %q %+v", got.ReviewsRead, got.ReviewDecision, got.Reviews)
	}
	if !got.Conflict || got.Mergeable != factory.MergeableNo {
		t.Errorf("conflict = %v mergeable %q", got.Conflict, got.Mergeable)
	}
	if got.FilesHead != headFull || got.FilesTotal != 2 || len(got.Files) != 2 || got.Files[0].Path != "login.go" || got.Files[0].Added != 3 {
		t.Errorf("files = %q %d %+v", got.FilesHead, got.FilesTotal, got.Files)
	}
	if got.ForgeTitle != "Fix login" {
		t.Errorf("forge title = %q", got.ForgeTitle)
	}
}

func TestFollowWithNoStatusesAndNoConflictIsMergeableWithNoWorkflows(t *testing.T) {
	f := newFake(t)
	pr := pullPayload(9, "OPEN", false)
	pr["participants"] = []any{map[string]any{"approved": true, "state": "approved", "user": map[string]any{"nickname": "alice"}}}
	followRoutes(f, pr, []any{}, []any{map[string]any{"status": "modified", "new": map[string]any{"path": "a.go"}}})
	f.on("GET", repoPath+"/pullrequests/9/diff", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("diff --git a/a.go b/a.go\n"))
	})
	got, err := f.source("acme/widgets").Follow(context.Background(), jobItem(9))
	if err != nil {
		t.Fatal(err)
	}
	if !got.ChecksRead || !got.NoWorkflows || got.CI != "" || got.Mergeable != factory.MergeableYes || got.Conflict {
		t.Errorf("got %+v", got)
	}
	if got.ReviewDecision != "approved" {
		t.Errorf("decision = %q", got.ReviewDecision)
	}
	if got.NoChecksSince.IsZero() {
		t.Error("Follow must settle the no-checks reading")
	}
}

func TestFollowAMergedOrClosedPullRequest(t *testing.T) {
	f := newFake(t)
	pr := pullPayload(9, "MERGED", false)
	pr["closed_by"] = map[string]any{"nickname": "alice"}
	pr["merge_commit"] = map[string]any{"hash": "abcdef123456"}
	f.json("GET", repoPath+"/pullrequests/9", 200, pr)
	f.commitRoutes()
	got, err := f.source("acme/widgets").Follow(context.Background(), jobItem(9))
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 1, 10, 0, 0, 123456000, time.UTC)
	if got.State != factory.PRMerged || got.MergedBy != "alice" || !got.MergedAt.Equal(want) {
		t.Errorf("got state %q by %q at %v", got.State, got.MergedBy, got.MergedAt)
	}
	for _, s := range []string{"DECLINED", "SUPERSEDED"} {
		f.json("GET", repoPath+"/pullrequests/9", 200, pullPayload(9, s, false))
		got, err := f.source("acme/widgets").Follow(context.Background(), jobItem(9))
		if err != nil || got.State != factory.PRClosed || got.MergedBy != "" {
			t.Errorf("%s: state %q by %q err %v, want closed", s, got.State, got.MergedBy, err)
		}
	}
}

func TestFollowRefusesAJobWithNoPullRequest(t *testing.T) {
	f := newFake(t)
	if _, err := f.source("acme/widgets").Follow(context.Background(), jobItem(0)); err == nil {
		t.Fatal("want a refusal")
	}
	if len(f.called()) != 0 {
		t.Fatal("nothing may be read")
	}
}

func TestFollowReportsAStatusesFailureAsAProblemNotARead(t *testing.T) {
	f := newFake(t)
	f.json("GET", repoPath+"/pullrequests/9", 200, pullPayload(9, "OPEN", false))
	f.commitRoutes()
	f.json("GET", repoPath+"/commit/"+headFull+"/statuses", 503, map[string]any{"type": "error", "error": map[string]any{"message": "Service unavailable"}})
	f.json("GET", repoPath+"/pullrequests/9/diffstat", 200, map[string]any{"values": []any{}})
	got, err := f.source("acme/widgets").Follow(context.Background(), jobItem(9))
	if err != nil {
		t.Fatal(err)
	}
	if got.ChecksRead || len(got.Problems) != 1 || got.Problems[0].Area != "checks" || !got.Problems[0].Retryable {
		t.Fatalf("got read %v problems %+v", got.ChecksRead, got.Problems)
	}
	if got.FilesHead != "" {
		t.Errorf("an empty diffstat must not read as a change of no files: %q", got.FilesHead)
	}
}

func mergeAction(commit, method string) factory.Action {
	return factory.Action{Verb: "merge", Item: jobItem(9), Commit: commit, Method: method}
}

func TestMergeRefusesWithoutACommit(t *testing.T) {
	f := newFake(t)
	if _, err := f.source("acme/widgets").Write(context.Background(), mergeAction("", "")); err == nil {
		t.Fatal("a merge with no commit must be refused")
	}
	if len(f.called()) != 0 {
		t.Fatalf("nothing may be sent: %v", f.called())
	}
}

func TestMergeRefusesWhenTheHeadMoved(t *testing.T) {
	f := newFake(t)
	f.json("GET", repoPath+"/pullrequests/9", 200, pullPayload(9, "OPEN", false))
	f.commitRoutes()
	_, err := f.source("acme/widgets").Write(context.Background(), mergeAction("3333333333333333333333333333333333333333", ""))
	if err == nil || !strings.Contains(err.Error(), "moved") {
		t.Fatalf("err = %v, want a head-moved refusal", err)
	}
	if anyPrefix(f.called(), "POST ") {
		t.Fatalf("nothing may be merged: %v", f.called())
	}
}

func TestMergeSendsTheMappedStrategy(t *testing.T) {
	for method, want := range map[string]any{"merge": "merge_commit", "squash": "squash", "rebase": "rebase_fast_forward", "": nil} {
		f := newFake(t)
		f.json("GET", repoPath+"/pullrequests/9", 200, pullPayload(9, "OPEN", false))
		f.commitRoutes()
		merged := pullPayload(9, "MERGED", false)
		merged["merge_commit"] = map[string]any{"hash": "abcdef123456"}
		f.json("POST", repoPath+"/pullrequests/9/merge", 200, merged)
		f.json("GET", repoPath+"/commit/abcdef123456", 200, map[string]any{"hash": "abcdef1234567890abcdef1234567890abcdef12"})
		a := mergeAction(headFull, method)
		a.BeforeWrite = func(context.Context) error { f.mark("before"); return nil }
		got, err := f.source("acme/widgets").Write(context.Background(), a)
		if err != nil {
			t.Fatalf("%q: %v", method, err)
		}
		body := f.body("POST " + repoPath + "/pullrequests/9/merge")
		if body["merge_strategy"] != want || body["close_source_branch"] != false {
			t.Errorf("%q: merge body = %v, want strategy %v", method, body, want)
		}
		if got.Number != 9 || got.URL != prURL(9) || got.ID != "abcdef1234567890abcdef1234567890abcdef12" {
			t.Errorf("%q: receipt = %+v", method, got)
		}
		calls := f.called()
		if index(calls, "before") != index(calls, "POST "+repoPath+"/pullrequests/9/merge")-1 {
			t.Errorf("%q: BeforeWrite must run immediately before the merge: %v", method, calls)
		}
	}
	f := newFake(t)
	if _, err := f.source("acme/widgets").Write(context.Background(), mergeAction(headFull, "octopus")); err == nil {
		t.Fatal("an unknown merge method must be refused")
	}
}

func TestMergeAcceptsAnAbbreviatedCommitByPrefix(t *testing.T) {
	f := newFake(t)
	f.json("GET", repoPath+"/pullrequests/9", 200, pullPayload(9, "OPEN", false))
	f.commitRoutes()
	f.json("POST", repoPath+"/pullrequests/9/merge", 200, pullPayload(9, "MERGED", false))
	if _, err := f.source("acme/widgets").Write(context.Background(), mergeAction(headFull[:12], "squash")); err != nil {
		t.Fatal(err)
	}
}

func TestUpdatePRBodyUpdatesOnlyTheLinkedPullRequest(t *testing.T) {
	f := newFake(t)
	f.json("GET", repoPath+"/pullrequests/9", 200, pullPayload(9, "OPEN", true))
	f.commitRoutes()
	f.json("PUT", repoPath+"/pullrequests/9", 200, pullPayload(9, "OPEN", true))
	s := f.source("acme/widgets")
	if err := s.UpdatePRBody(context.Background(), jobItem(9), "Repaired proof."); err != nil {
		t.Fatal(err)
	}
	body := f.body("PUT " + repoPath + "/pullrequests/9")
	if body["title"] != "Fix login" || body["description"] != "Repaired proof." {
		t.Errorf("body = %v", body)
	}
	if _, ok := body["draft"]; ok {
		t.Errorf("UpdatePRBody must never change draft state: %v", body)
	}
	if anyPrefix(f.called(), "POST ") {
		t.Fatalf("UpdatePRBody must never create: %v", f.called())
	}
	if err := s.UpdatePRBody(context.Background(), jobItem(0), "x"); err == nil {
		t.Fatal("a job with no linked pull request must be refused")
	}
}

func TestUpdatePRBodyKeepsADescriptionAPublicActEdited(t *testing.T) {
	f := newFake(t)
	pr := pullPayload(9, "OPEN", true)
	pr["description"] = "Edited by a person."
	f.json("GET", repoPath+"/pullrequests/9", 200, pr)
	f.commitRoutes()
	f.json("PUT", repoPath+"/pullrequests/9", 200, pr)
	it := jobItem(9)
	it.PullRequest.Title, it.PullRequest.Body = "Edited title", "Edited by a person."
	if err := f.source("acme/widgets").UpdatePRBody(context.Background(), it, "Proof."); err != nil {
		t.Fatal(err)
	}
	body := f.body("PUT " + repoPath + "/pullrequests/9")
	if body["title"] != "Edited title" || body["description"] != "Edited by a person." {
		t.Errorf("body = %v", body)
	}
}

func TestReadyChecksThenMarksTheDraftReady(t *testing.T) {
	f := newFake(t)
	ready := false
	pr := func() map[string]any {
		p := pullPayload(9, "OPEN", !ready)
		p["participants"] = []any{map[string]any{"approved": true, "state": "approved", "user": map[string]any{"nickname": "alice"}}}
		return p
	}
	f.on("GET", repoPath+"/pullrequests/9", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, pr()) })
	f.commitRoutes()
	f.json("GET", repoPath+"/commit/"+headFull+"/statuses", 200, map[string]any{"values": []any{map[string]any{"key": "build", "name": "Build", "state": "SUCCESSFUL"}}})
	f.json("GET", repoPath+"/pullrequests/9/diffstat", 200, map[string]any{"values": []any{map[string]any{"status": "modified", "new": map[string]any{"path": "login.go"}}}})
	f.on("GET", repoPath+"/pullrequests/9/diff", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("diff --git a/login.go b/login.go\n+fixed\n"))
	})
	f.on("PUT", repoPath+"/pullrequests/9", func(w http.ResponseWriter, r *http.Request) { ready = true; reply(w, 200, pr()) })

	s := f.source("acme/widgets")
	it := jobItem(9)
	it.Cap = 10
	it.Autonomy = factory.AutonomyAuto
	first, err := s.Follow(context.Background(), it)
	if err != nil {
		t.Fatal(err)
	}
	if first.ReadinessKey == "" || !strings.Contains(first.ReadinessContext, "diff --git a/login.go") {
		t.Fatalf("Follow must capture readiness material: key %q problems %+v", first.ReadinessKey, first.Problems)
	}
	it.PullRequest = &first
	it.FollowUp = &factory.PRFollowUp{Kind: "readiness", Readiness: &factory.PRReadiness{Key: first.ReadinessKey, Head: first.HeadSHA, State: "reviewed"}}

	got, err := s.ReadyChecked(context.Background(), it, func(context.Context) error { f.mark("check"); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got.Draft {
		t.Fatal("the pull request must read ready afterwards")
	}
	body := f.body("PUT " + repoPath + "/pullrequests/9")
	if body["draft"] != false || body["title"] != "Fix login" || body["description"] != "Proof of the fix." {
		t.Errorf("ready body = %v", body)
	}
	calls := f.called()
	if index(calls, "check") != index(calls, "PUT "+repoPath+"/pullrequests/9")-1 {
		t.Errorf("the check must run immediately before the write: %v", calls)
	}
}

func TestReadyRefusesWithoutAReviewedSnapshot(t *testing.T) {
	f := newFake(t)
	if _, err := f.source("acme/widgets").Ready(context.Background(), jobItem(9)); err == nil {
		t.Fatal("want a refusal")
	}
	if anyPrefix(f.called(), "PUT ") {
		t.Fatal("nothing may be written")
	}
}

func TestAPIErrorSurfacesTheMessageAndNeverTheToken(t *testing.T) {
	f := newFake(t)
	f.json("GET", repoPath+"/pullrequests/9", 403, map[string]any{"type": "error", "error": map[string]any{
		"message": "Your credentials lack one or more required privilege scopes.",
		"detail":  "Token " + testToken + " needs read:pullrequest:bitbucket",
	}})
	_, err := f.source("acme/widgets").Follow(context.Background(), jobItem(9))
	if err == nil {
		t.Fatal("want an error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "lack one or more required privilege scopes") || !strings.Contains(msg, "write:pullrequest:bitbucket") || !strings.Contains(msg, "API token") {
		t.Errorf("error = %q", msg)
	}
	if strings.Contains(msg, testToken) {
		t.Fatalf("the token leaked: %q", msg)
	}
	var apiErr *bitbucket.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 403 {
		t.Errorf("want an *APIError with status 403, got %T %v", err, err)
	}
}

func TestClientMeReadsTheConnectedAccount(t *testing.T) {
	f := newFake(t)
	f.json("GET", "/2.0/user", 200, map[string]any{"account_id": "557058:abc", "nickname": "dev", "display_name": "Dev One", "uuid": "{u-1}"})
	me, err := f.client().Me(context.Background())
	if err != nil || me.Nickname != "dev" || me.AccountID != "557058:abc" || me.DisplayName != "Dev One" || me.UUID != "{u-1}" {
		t.Fatalf("Me = %+v, %v", me, err)
	}
}
