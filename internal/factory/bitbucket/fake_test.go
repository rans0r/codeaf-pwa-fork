package bitbucket_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/bitbucket"
)

const (
	testEmail = "dev@example.com"
	testToken = "ATATT-very-secret-token"
	headFull  = "1111111111111111111111111111111111111111"
	baseFull  = "2222222222222222222222222222222222222222"
	repoPath  = "/2.0/repositories/acme/widgets"
)

// fakeBitbucket is an in-process Bitbucket Cloud that serves exactly the
// routes a test registers, checks the basic-auth credentials on every call and
// records each request, so a test can assert what was sent and in which order.
type fakeBitbucket struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	routes map[string]http.HandlerFunc
	calls  []string
	bodies map[string][]map[string]any
}

func newFake(t *testing.T) *fakeBitbucket {
	t.Helper()
	f := &fakeBitbucket{t: t, routes: map[string]http.HandlerFunc{}, bodies: map[string][]map[string]any{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeBitbucket) serve(w http.ResponseWriter, r *http.Request) {
	user, pass, ok := r.BasicAuth()
	if !ok || user != testEmail || pass != testToken {
		f.t.Errorf("%s %s: basic auth = %q/%q, want the account email and token", r.Method, r.URL.Path, user, pass)
	}
	key := r.Method + " " + r.URL.Path
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.calls = append(f.calls, key)
	if len(raw) > 0 {
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			f.t.Errorf("%s: body is not JSON: %s", key, raw)
		}
		f.bodies[key] = append(f.bodies[key], body)
	}
	h := f.routes[key]
	f.mu.Unlock()
	if h == nil {
		f.t.Errorf("unexpected request %s", key)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	h(w, r)
}

func (f *fakeBitbucket) on(method, path string, h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[method+" "+path] = h
}

func (f *fakeBitbucket) json(method, path string, status int, v any) {
	f.on(method, path, func(w http.ResponseWriter, r *http.Request) { reply(w, status, v) })
}

func (f *fakeBitbucket) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// mark records a moment that is not a request (BeforeWrite running), so a
// test can see where it fell among the requests.
func (f *fakeBitbucket) mark(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeBitbucket) body(key string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	list := f.bodies[key]
	if len(list) == 0 {
		f.t.Fatalf("no body was sent to %s", key)
	}
	return list[len(list)-1]
}

func (f *fakeBitbucket) client() *bitbucket.Client {
	c := bitbucket.New(testEmail, testToken)
	c.Base = f.srv.URL + "/2.0"
	return c
}

func (f *fakeBitbucket) source(repos ...string) *bitbucket.Source {
	return bitbucket.NewSource(f.client(), repos)
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// pullPayload is a pull request as Bitbucket Cloud answers it, with the
// abbreviated commit hashes its pull-request resources carry.
func pullPayload(id int, state string, draft bool) map[string]any {
	return map[string]any{
		"id":           id,
		"title":        "Fix login",
		"description":  "Proof of the fix.",
		"state":        state,
		"draft":        draft,
		"links":        map[string]any{"html": map[string]any{"href": prURL(id)}},
		"source":       map[string]any{"branch": map[string]any{"name": "codeaf/job-7"}, "commit": map[string]any{"hash": headFull[:12]}},
		"destination":  map[string]any{"branch": map[string]any{"name": "main"}, "commit": map[string]any{"hash": baseFull[:12]}},
		"reviewers":    []any{map[string]any{"uuid": "{r-1}", "nickname": "carol"}},
		"participants": []any{},
		"updated_on":   "2026-12-01T10:00:00.123456+00:00",
	}
}

func prURL(id int) string {
	return "https://bitbucket.org/acme/widgets/pull-requests/" + strconv.Itoa(id)
}

// commitRoutes serves the commit lookups that widen an abbreviated hash.
func (f *fakeBitbucket) commitRoutes() {
	f.json("GET", repoPath+"/commit/"+headFull[:12], 200, map[string]any{"hash": headFull})
	f.json("GET", repoPath+"/commit/"+baseFull[:12], 200, map[string]any{"hash": baseFull})
}

// jobItem is a Jira job whose repository lives on Bitbucket, with or without
// the pull request it opened.
func jobItem(pr int) factory.Item {
	it := factory.Item{ID: 7, Repo: "acme/widgets", Title: "Fix login", URL: "https://acme.atlassian.net/browse/WID-7"}
	if pr > 0 {
		it.PullRequest = &factory.PullRequest{Number: pr, URL: prURL(pr)}
	}
	return it
}

func index(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}

func anyPrefix(list []string, prefix string) bool {
	for _, x := range list {
		if strings.HasPrefix(x, prefix) {
			return true
		}
	}
	return false
}
