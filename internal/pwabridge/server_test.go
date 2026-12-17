package pwabridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
)

type bench struct {
	srv     *httptest.Server
	repo    string
	engines chan *fakeEngine
	reg     *Registry
}

func newBench(t *testing.T, logins ...string) *bench {
	t.Helper()
	repo := t.TempDir()
	b := &bench{repo: repo, engines: make(chan *fakeEngine, 4)}
	b.reg = NewRegistry(RegistryConfig{
		Repos: []string{repo},
		Open: func(context.Context, string) (Engine, error) {
			eng := newFakeEngine()
			eng.state = Snapshot{Title: "bench"}
			b.engines <- eng
			return eng, nil
		},
	})
	site := fstest.MapFS{
		"index.html":           {Data: []byte("<html>app</html>")},
		"sw.js":                {Data: []byte("self")},
		"assets/app-abc123.js": {Data: []byte("js")},
	}
	b.srv = httptest.NewServer(Handler(ServerConfig{
		Registry: b.reg,
		Static:   site,
		Logins:   logins,
		AnyLogin: len(logins) == 0,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Version:  "test",
	}))
	t.Cleanup(func() {
		b.srv.Close()
		b.reg.Close()
	})
	return b
}

type phone struct {
	t  *testing.T
	ws *websocket.Conn
}

func (b *bench) dial(t *testing.T, header http.Header) *phone {
	t.Helper()
	ctx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(b.srv.URL, "http")+"/ws", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close(websocket.StatusNormalClosure, "") })
	return &phone{t: t, ws: ws}
}

func (p *phone) send(a Action) {
	p.t.Helper()
	raw, _ := json.Marshal(a)
	if err := p.ws.Write(context.Background(), websocket.MessageText, raw); err != nil {
		p.t.Fatal(err)
	}
}

func (p *phone) next() Frame {
	p.t.Helper()
	ctx, done := context.WithTimeout(context.Background(), 3*time.Second)
	defer done()
	_, raw, err := p.ws.Read(ctx)
	if err != nil {
		p.t.Fatal(err)
	}
	var f Frame
	if err := json.Unmarshal(raw, &f); err != nil {
		p.t.Fatal(err)
	}
	return f
}

// until reads frames until one of type typ arrives.
func (p *phone) until(typ string) Frame {
	p.t.Helper()
	for range 50 {
		if f := p.next(); f.Type == typ {
			return f
		}
	}
	p.t.Fatalf("no %s frame", typ)
	return Frame{}
}

func TestPhoneAttachesSendsAndSeesTheTurn(t *testing.T) {
	b := newBench(t)
	p := b.dial(t, nil)

	hello := p.next()
	if hello.Type != FrameHello || hello.Version != ProtocolVersion || len(hello.Repos) != 1 || hello.Repos[0].Path != b.repo {
		t.Fatalf("hello = %+v", hello)
	}

	p.send(Action{Type: ActionAttach, Ref: "a1", Repo: b.repo})
	snap := p.next()
	if snap.Type != FrameSnapshot || snap.Ref != "a1" || snap.Snapshot.Title != "bench" {
		t.Fatalf("attach answered %+v", snap)
	}
	eng := <-b.engines

	p.send(Action{Type: ActionSubmit, Ref: "s1", Text: "hello", Mode: ModeSend})
	if ack := p.until(FrameAck); ack.Ref != "s1" {
		t.Fatalf("ack = %+v", ack)
	}
	eng.emit(Event{Kind: KindSaid, Text: "hello"})
	ev := p.until(FrameEvent)
	if ev.Event.Seq != 1 || ev.Event.Kind != KindSaid || ev.Repo != b.repo {
		t.Fatalf("event = %+v", ev)
	}
	eng.mu.Lock()
	sent := eng.submitted
	eng.mu.Unlock()
	if len(sent) != 1 || sent[0] != "send:hello" {
		t.Fatalf("engine got %v", sent)
	}

	p.send(Action{Type: ActionApproval, Ref: "q1", ApprovalID: 4, Decision: DecisionAlwaysAllow})
	p.until(FrameAck)
	p.send(Action{Type: ActionApproval, Ref: "q2", ApprovalID: 4, Decision: "maybe"})
	if f := p.until(FrameError); f.Code != CodeBadRequest || f.Ref != "q2" {
		t.Fatalf("bad decision answered %+v", f)
	}
	eng.mu.Lock()
	answered := eng.answered
	eng.mu.Unlock()
	if len(answered) != 1 || answered[0] != "consent/2" {
		t.Fatalf("answers = %v", answered)
	}
}

func TestPhoneComingBackGetsOnlyWhatItMissed(t *testing.T) {
	b := newBench(t)
	first := b.dial(t, nil)
	first.next()
	first.send(Action{Type: ActionAttach, Repo: b.repo})
	snap := first.next()
	if snap.Snapshot == nil || snap.Snapshot.Epoch == "" {
		t.Fatalf("first attach answered %+v", snap)
	}
	eng := <-b.engines
	for _, s := range []string{"a", "b", "c"} {
		eng.emit(Event{Kind: KindText, Text: s})
	}
	first.until(FrameEvent)
	_ = first.ws.Close(websocket.StatusNormalClosure, "")

	again := b.dial(t, nil)
	again.next()
	again.send(Action{Type: ActionAttach, Ref: "r", Repo: b.repo, Epoch: snap.Snapshot.Epoch, LastSeq: 1})
	if ack := again.next(); ack.Type != FrameAck || ack.Ref != "r" {
		t.Fatalf("reattach answered %+v", ack)
	}
	if f := again.next(); f.Event == nil || f.Event.Seq != 2 {
		t.Fatalf("replay started at %+v", f)
	}
	if f := again.next(); f.Event == nil || f.Event.Seq != 3 || f.Event.Text != "c" {
		t.Fatalf("replay continued with %+v", f)
	}
}

func TestActionsBeforeAttachAndUnknownFoldersAreRefused(t *testing.T) {
	b := newBench(t)
	p := b.dial(t, nil)
	p.next()
	p.send(Action{Type: ActionSubmit, Ref: "x", Text: "hi"})
	if f := p.next(); f.Code != CodeNotAttached {
		t.Fatalf("submit before attach: %+v", f)
	}
	p.send(Action{Type: ActionAttach, Ref: "y", Repo: "/etc"})
	if f := p.next(); f.Code != CodeNotOffered {
		t.Fatalf("attach outside the list: %+v", f)
	}
	p.send(Action{Type: ActionAttach, Ref: "z", Repo: b.repo + "/../" + filepath.Base(b.repo) + "/."})
	if f := p.next(); f.Type != FrameSnapshot {
		t.Fatalf("a path that cleans to an offered repo: %+v", f)
	}
	p.send(Action{Type: ActionPing, Ref: "p"})
	if f := p.until(FramePong); f.Ref != "p" {
		t.Fatalf("pong = %+v", f)
	}
}

func TestLoginsAreCheckedOnEverythingButHealth(t *testing.T) {
	b := newBench(t, "me@example.com")
	get := func(path, login string) int {
		req, _ := http.NewRequest(http.MethodGet, b.srv.URL+path, nil)
		if login != "" {
			req.Header.Set(LoginHeader, login)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	for _, path := range []string{"/", "/api/repos", "/ws"} {
		if code := get(path, ""); code != http.StatusForbidden {
			t.Errorf("%s with no login: %d", path, code)
		}
		if code := get(path, "someone@else.com"); code != http.StatusForbidden {
			t.Errorf("%s with another login: %d", path, code)
		}
	}
	if code := get("/healthz", ""); code != http.StatusOK {
		t.Errorf("healthz: %d", code)
	}
	if code := get("/api/repos", "me@example.com"); code != http.StatusOK {
		t.Errorf("repos with the right login: %d", code)
	}
	p := b.dial(t, http.Header{LoginHeader: {"me@example.com"}})
	if hello := p.next(); hello.Login != "me@example.com" {
		t.Fatalf("hello login = %q", hello.Login)
	}
}

func TestAnotherSitesPageCannotOpenTheSocket(t *testing.T) {
	b := newBench(t)
	ctx, done := context.WithTimeout(context.Background(), 3*time.Second)
	defer done()
	_, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(b.srv.URL, "http")+"/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {"https://evil.example"}},
	})
	if err == nil {
		t.Fatal("a cross-site page opened the socket")
	}
	if res != nil && res.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d", res.StatusCode)
	}
}

func TestStaticFilesAndTheirCaching(t *testing.T) {
	b := newBench(t)
	check := func(path string, status int, body, cache string) {
		t.Helper()
		res, err := http.Get(b.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("%s: status %d", path, res.StatusCode)
		}
		if body != "" && string(got) != body {
			t.Fatalf("%s: body %q", path, got)
		}
		if cache != "" && res.Header.Get("Cache-Control") != cache {
			t.Fatalf("%s: cache %q", path, res.Header.Get("Cache-Control"))
		}
		if res.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatalf("%s: security headers missing", path)
		}
	}
	check("/", 200, "<html>app</html>", "no-cache")
	check("/projects/codeaf", 200, "<html>app</html>", "no-cache")
	check("/assets", 200, "<html>app</html>", "no-cache")
	check("/sw.js", 200, "self", "no-cache")
	check("/assets/app-abc123.js", 200, "js", "public, max-age=31536000, immutable")
	check("/assets/missing.js", 404, "", "")
	check("/healthz", 200, "", "no-store")
}

func TestRegistryOffersGitFoldersUnderARoot(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"alpha", "beta", "notes"} {
		_ = os.MkdirAll(filepath.Join(root, name), 0o755)
	}
	_ = os.MkdirAll(filepath.Join(root, "alpha", ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "beta", ".git"), []byte("gitdir: elsewhere"), 0o644)
	reg := NewRegistry(RegistryConfig{Roots: []string{root}})
	defer reg.Close()
	list := reg.List()
	if len(list) != 2 || list[0].Name != "alpha" || list[1].Name != "beta" {
		t.Fatalf("list = %+v", list)
	}
	if _, err := reg.Get(context.Background(), filepath.Join(root, "notes")); !errors.Is(err, ErrNotOffered) {
		t.Fatalf("a folder with no .git: %v", err)
	}
}

func TestRegistryLetsIdleConversationsGo(t *testing.T) {
	repo := t.TempDir()
	var opened []*fakeEngine
	reg := NewRegistry(RegistryConfig{Repos: []string{repo}, Open: func(context.Context, string) (Engine, error) {
		eng := newFakeEngine()
		opened = append(opened, eng)
		return eng, nil
	}})
	reg.cfg.Idle = time.Minute
	defer reg.Close()

	h, err := reg.Get(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := h.Attach(h.Epoch(), 0)
	reg.reapAt(time.Now().Add(2 * time.Minute))
	if reg.Open() != 1 {
		t.Fatal("a watched conversation was let go")
	}
	sub.Sub.Close()
	reg.reapAt(time.Now().Add(4 * time.Minute))
	<-h.Done()
	if reg.Open() != 0 {
		t.Fatal("an idle conversation was kept")
	}
	if _, err := reg.Get(context.Background(), repo); err != nil || len(opened) != 2 {
		t.Fatalf("reopen: %v, opened %d", err, len(opened))
	}
}

func TestNoLoginListLetsNobodyIn(t *testing.T) {
	srv := httptest.NewServer(Handler(ServerConfig{
		Registry: NewRegistry(RegistryConfig{}),
		Static:   fstest.MapFS{"index.html": {Data: []byte("app")}},
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}))
	defer srv.Close()
	for _, path := range []string{"/", "/api/repos", "/ws"} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		req.Header.Set(LoginHeader, "me@example.com")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %d", path, res.StatusCode)
		}
	}
}

func TestAnEncodedLoginIsDecodedBeforeChecking(t *testing.T) {
	b := newBench(t, "zoë@example.com")
	req, _ := http.NewRequest(http.MethodGet, b.srv.URL+"/api/repos", nil)
	req.Header.Set(LoginHeader, "=?utf-8?q?zo=C3=AB@example.com?=")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
}

func TestActionsReachTheEngineInTheOrderSent(t *testing.T) {
	b := newBench(t)
	p := b.dial(t, nil)
	p.next()
	p.send(Action{Type: ActionAttach, Repo: b.repo})
	eng := <-b.engines
	const n = 20
	for i := range n {
		p.send(Action{Type: ActionSubmit, Ref: fmt.Sprint(i), Text: fmt.Sprint(i), Mode: ModeQueue})
	}
	for range n {
		p.until(FrameAck)
	}
	eng.mu.Lock()
	got := append([]string{}, eng.submitted...)
	eng.mu.Unlock()
	if len(got) != n {
		t.Fatalf("engine got %v", got)
	}
	for i, s := range got {
		if s != fmt.Sprintf("queue:%d", i) {
			t.Fatalf("engine got %v", got)
		}
	}
}

// Moving to another project lets go of the first one's feed: nothing from it
// arrives after the second one's snapshot.
func TestAttachingElsewhereLetsGoOfTheOldFeed(t *testing.T) {
	b := newBench(t)
	other := t.TempDir()
	b.reg.cfg.Repos = append(b.reg.cfg.Repos, other)
	p := b.dial(t, nil)
	p.next()
	p.send(Action{Type: ActionAttach, Repo: b.repo})
	p.until(FrameSnapshot)
	first := <-b.engines
	for range 50 {
		first.emit(Event{Kind: KindText, Text: "old"})
	}
	p.send(Action{Type: ActionAttach, Ref: "two", Repo: other})
	for {
		f := p.next()
		if f.Type == FrameSnapshot && f.Ref == "two" {
			break
		}
	}
	for range 20 {
		first.emit(Event{Kind: KindText, Text: "old"})
	}
	p.send(Action{Type: ActionPing, Ref: "end"})
	for {
		f := p.next()
		if f.Type == FramePong {
			return
		}
		if f.Repo == b.repo {
			t.Fatalf("the old project's frame arrived after the switch: %+v", f)
		}
	}
}

// A stop pressed while a send waits behind another action means that send is
// not carried out.
func TestAStopCallsOffASendStillWaiting(t *testing.T) {
	b := newBench(t)
	p := b.dial(t, nil)
	p.next()
	p.send(Action{Type: ActionAttach, Repo: b.repo})
	p.until(FrameSnapshot)
	eng := <-b.engines
	eng.mu.Lock()
	eng.block = make(chan struct{})
	eng.entered = make(chan struct{}, 1)
	eng.mu.Unlock()
	p.send(Action{Type: ActionSubmit, Ref: "one", Text: "one"})
	p.send(Action{Type: ActionSubmit, Ref: "two", Text: "two"})
	<-eng.entered
	p.send(Action{Type: ActionCancel, Ref: "stop"})
	p.until(FrameAck)
	eng.mu.Lock()
	close(eng.block)
	eng.mu.Unlock()
	for {
		f := p.next()
		if f.Ref == "two" {
			if f.Type != FrameError {
				t.Fatalf("the waiting send was carried out: %+v", f)
			}
			break
		}
	}
	eng.mu.Lock()
	defer eng.mu.Unlock()
	if len(eng.submitted) != 1 || eng.cancels < 2 {
		t.Fatalf("submitted %v, cancels %d", eng.submitted, eng.cancels)
	}
}
