package serve_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/serve"
)

// toServer sends every request to server, whatever host it names, the way a
// connection's signed client reaches Bitbucket.
type toServer struct{ server *url.URL }

func (s toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = s.server.Scheme, s.server.Host
	return http.DefaultTransport.RoundTrip(r)
}

func mustRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// OPEN A PULL REQUEST WORKS ON A FOLDER ON BITBUCKET, beside GitHub: with the
// Bitbucket connector connected, a finished folder job offers it, its branch
// is pushed with the person's own git, and a draft pull request is opened.
func TestAFinishedFolderJobOnBitbucketOpensItsPullRequest(t *testing.T) {
	var created map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/2.0/repositories/acme/widget":
			_, _ = w.Write([]byte(`{"mainbranch":{"name":"main"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/2.0/repositories/acme/widget/pullrequests":
			_, _ = w.Write([]byte(`{"values":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/2.0/repositories/acme/widget/pullrequests":
			_ = json.NewDecoder(r.Body).Decode(&created)
			_, _ = w.Write([]byte(`{"id":3,"links":{"html":{"href":"https://bitbucket.org/acme/widget/pull-requests/3"}},"source":{"branch":{"name":"factory/1-tidy"}}}`))
		default:
			http.Error(w, r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer api.Close()
	address, _ := url.Parse(api.URL)

	f := personalFolders(t)
	f.h.Close()
	f.cfg.GitHubToken = nil
	f.cfg.Bitbucket = func(context.Context) *http.Client { return &http.Client{Transport: toServer{address}} }
	f.h = serve.New(f.seam, f.cfg)
	t.Cleanup(func() { f.h.Close() })

	bare := filepath.Join(t.TempDir(), "remote.git")
	mustRun(t, "", "init", "-q", "--bare", bare)
	top, _ := gitFolder(t, "https://bitbucket.org/acme/widget.git")
	// The push goes to a local stand-in; the folder still says bitbucket.org.
	mustRun(t, top, "config", "url."+bare+".pushInsteadOf", "https://bitbucket.org/acme/widget.git")
	mustRun(t, top, "branch", "factory/1-tidy")
	head := mustRun(t, top, "rev-parse", "HEAD")
	it, err := f.st.Create(factory.Item{Repo: top, Kind: factory.KindIssue, Title: "Tidy", State: factory.StateShipped, HeadCommit: head,
		Stream: &factory.Stream{Log: []factory.LogLine{{Text: "branch: factory/1-tidy"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if j := f.read(t, it); !j.Can.OpenPR {
		t.Fatal("a finished folder job on Bitbucket did not offer Open a pull request")
	}
	w := verbRequest(f.h, "POST", fmt.Sprintf("/v1/jobs/%d/open_pr", it.ID), "{}")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "https://bitbucket.org/acme/widget/pull-requests/3") {
		t.Fatalf("open_pr = %d %s", w.Code, w.Body)
	}
	if pushed := mustRun(t, bare, "rev-parse", "refs/heads/factory/1-tidy"); pushed != head {
		t.Fatalf("pushed %s, want %s", pushed, head)
	}
	if created["draft"] != true || created["title"] != "Tidy" {
		t.Fatalf("created = %+v", created)
	}
	if got, _ := f.st.Get(it.ID); got.FolderPR == nil || got.FolderPR.Number != 3 {
		t.Fatalf("kept pull request = %+v", got.FolderPR)
	}
}
