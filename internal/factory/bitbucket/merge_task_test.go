package bitbucket_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory/bitbucket"
)

// queueMerge answers the merge with a 202 whose Location is the task-status
// endpoint, as Bitbucket does for a merge that outlasts its timeout or joins
// a merge queue.
func queueMerge(f *fakeBitbucket) {
	f.on("POST", repoPath+"/pullrequests/9/merge", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", f.srv.URL+repoPath+"/pullrequests/9/merge/task-status/t1")
		reply(w, http.StatusAccepted, map[string]any{"task_status": "PENDING"})
	})
}

func TestAMergeBitbucketQueuedIsReportedOnlyOnceItHasHappened(t *testing.T) {
	defer bitbucket.SetMergeWait(time.Millisecond, 5*time.Second)()
	f := newFake(t)
	f.json("GET", repoPath+"/pullrequests/9", 200, pullPayload(9, "OPEN", false))
	f.commitRoutes()
	queueMerge(f)
	var polls atomic.Int32
	merged := pullPayload(9, "MERGED", false)
	merged["merge_commit"] = map[string]any{"hash": "abcdef123456"}
	f.on("GET", repoPath+"/pullrequests/9/merge/task-status/t1", func(w http.ResponseWriter, r *http.Request) {
		if polls.Add(1) < 3 {
			reply(w, 200, map[string]any{"task_status": "PENDING"})
			return
		}
		reply(w, 200, map[string]any{"task_status": "SUCCESS", "merge_result": merged})
	})
	f.json("GET", repoPath+"/commit/abcdef123456", 200, map[string]any{"hash": "abcdef1234567890abcdef1234567890abcdef12"})
	got, err := f.source("acme/widgets").Write(context.Background(), mergeAction(headFull, "squash"))
	if err != nil {
		t.Fatal(err)
	}
	if polls.Load() < 3 || got.ID != "abcdef1234567890abcdef1234567890abcdef12" {
		t.Fatalf("receipt = %+v after %d polls, want the merge commit once the task succeeded", got, polls.Load())
	}
}

func TestAMergeBitbucketNeverFinishesIsNotReportedMerged(t *testing.T) {
	defer bitbucket.SetMergeWait(time.Millisecond, 50*time.Millisecond)()
	f := newFake(t)
	f.json("GET", repoPath+"/pullrequests/9", 200, pullPayload(9, "OPEN", false))
	f.commitRoutes()
	queueMerge(f)
	f.json("GET", repoPath+"/pullrequests/9/merge/task-status/t1", 200, map[string]any{"task_status": "PENDING"})
	_, err := f.source("acme/widgets").Write(context.Background(), mergeAction(headFull, "squash"))
	if err == nil || !strings.Contains(err.Error(), "not finished") {
		t.Fatalf("err = %v, want a merge still pending, never a merge reported done", err)
	}
}

func TestAMergeBitbucketFailsLaterIsRefused(t *testing.T) {
	defer bitbucket.SetMergeWait(time.Millisecond, 5*time.Second)()
	f := newFake(t)
	f.json("GET", repoPath+"/pullrequests/9", 200, pullPayload(9, "OPEN", false))
	f.commitRoutes()
	queueMerge(f)
	f.json("GET", repoPath+"/pullrequests/9/merge/task-status/t1", 409, map[string]any{"type": "error", "error": map[string]any{"message": "Merge conflict"}})
	_, err := f.source("acme/widgets").Write(context.Background(), mergeAction(headFull, "squash"))
	if err == nil || !strings.Contains(err.Error(), "Merge conflict") {
		t.Fatalf("err = %v, want Bitbucket's own refusal", err)
	}
}
