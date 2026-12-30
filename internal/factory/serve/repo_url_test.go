package serve_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
)

// A job's read links a Bitbucket repository's job to bitbucket.org, and a
// GitHub repository's to github.com.
func TestAJobReadLinksABitbucketRepositoryToBitbucket(t *testing.T) {
	f := personalWithoutGitHub(t)
	if err := f.st.SetRepos([]string{"team/api", "acme/web"}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRepoForges(map[string]string{"team/api": factory.ForgeBitbucket}); err != nil {
		t.Fatal(err)
	}
	for repo, want := range map[string]string{"team/api": "https://bitbucket.org/team/api", "acme/web": "https://github.com/acme/web"} {
		job := f.create(t, factory.Item{Repo: repo, Origin: factory.OriginTerminal, State: factory.StateNew})
		var read struct {
			RepoURL string `json:"repo_url"`
		}
		w := verbRequest(f.h, "GET", fmt.Sprintf("/v1/jobs/%d", job.ID), "")
		if err := json.Unmarshal(w.Body.Bytes(), &read); err != nil || read.RepoURL != want {
			t.Fatalf("%s job read repo_url = %q (%v), want %q", repo, read.RepoURL, err, want)
		}
		var queue struct {
			Jobs []struct {
				Repo    string `json:"repo"`
				RepoURL string `json:"repo_url"`
			} `json:"jobs"`
		}
		w = verbRequest(f.h, "GET", "/v1/queue", "")
		_ = json.Unmarshal(w.Body.Bytes(), &queue)
		for _, j := range queue.Jobs {
			if j.Repo == repo && j.RepoURL != want {
				t.Fatalf("%s queue repo_url = %q, want %q", repo, j.RepoURL, want)
			}
		}
	}
}
