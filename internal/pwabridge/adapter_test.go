package pwabridge

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Agent-Field/codeaf/internal/remote"
	"github.com/Agent-Field/codeaf/internal/session"
)

// wireAgent is the engine side of the adapter's tests: just enough of a
// conversation for a real remote engine to serve over a pipe.
type wireAgent struct {
	mu        sync.Mutex
	history   []session.DisplayEntry
	turns     []chan session.Event
	sent      []string
	follows   []string
	steered   []string
	stops     int
	questions chan session.Event
	answers   []session.Answer
	model     string
	points    []session.RewindPoint
	cuts      []int
	// cutErr is what RewindAt answers instead of cutting, as the engine's
	// words arrive over the wire.
	cutErr error
	// kept is the history a cut leaves.
	kept  []session.DisplayEntry
	tasks []string
}

func newWireAgent() *wireAgent {
	return &wireAgent{questions: make(chan session.Event, 16)}
}

func (a *wireAgent) open(text string, into *[]string) <-chan session.Event {
	a.mu.Lock()
	defer a.mu.Unlock()
	*into = append(*into, text)
	ch := make(chan session.Event, 64)
	a.turns = append(a.turns, ch)
	return ch
}

// turn is the n-th stream the agent handed out.
func (a *wireAgent) turn(t *testing.T, n int) chan session.Event {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		if len(a.turns) > n {
			ch := a.turns[n]
			a.mu.Unlock()
			return ch
		}
		a.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("turn %d never opened", n)
	return nil
}

func (a *wireAgent) Submit(_ context.Context, text string) (<-chan session.Event, error) {
	return a.open(text, &a.sent), nil
}

func (a *wireAgent) SubmitImage(ctx context.Context, text string, _ []session.Image) (<-chan session.Event, error) {
	return a.Submit(ctx, text)
}

func (a *wireAgent) FollowUp(text string) (<-chan session.Event, error) {
	return a.open(text, &a.follows), nil
}

func (a *wireAgent) Steer(text string) (<-chan session.Event, error) {
	return a.open(text, &a.steered), nil
}

func (a *wireAgent) Interrupt() { a.InterruptFor(session.StopByPerson) }

func (a *wireAgent) InterruptFor(session.StopDoor) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stops++
}

func (a *wireAgent) Compact(context.Context) error                             { return nil }
func (a *wireAgent) Close() error                                              { return nil }
func (a *wireAgent) SetContextWindow(int)                                      {}
func (a *wireAgent) ReasoningFor(string) string                                { return "" }
func (a *wireAgent) ReasoningLevels() map[string]string                        { return nil }
func (a *wireAgent) SetReasoningFor(string, string)                            {}
func (a *wireAgent) ResolveConsent(uint64, bool)                               {}
func (a *wireAgent) ResolveConsentRemember(uint64, bool, session.ConsentScope) {}
func (a *wireAgent) ResolveHarness(uint64, bool, string)                       {}
func (a *wireAgent) ResolveConnect(string, bool)                               {}
func (a *wireAgent) ResolveConnectKey(string, string)                          {}
func (a *wireAgent) NoteConnected(string, string)                              {}
func (a *wireAgent) Title() string                                             { return "a test conversation" }
func (a *wireAgent) Usage() session.Usage                                      { return session.Usage{} }
func (a *wireAgent) ContextTokens() int                                        { return 0 }
func (a *wireAgent) EarlierHistory() session.EarlierHistory                    { return session.EarlierHistory{} }

func (a *wireAgent) Model() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.model == "" {
		return "test-model"
	}
	return a.model
}

func (a *wireAgent) SetModel(model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.model = model
}

func (a *wireAgent) RewindPoints() []session.RewindPoint {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]session.RewindPoint{}, a.points...)
}

func (a *wireAgent) RewindAt(index int) ([]session.DisplayEntry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cutErr != nil {
		return nil, a.cutErr
	}
	a.cuts = append(a.cuts, index)
	dropped := a.history[len(a.kept):]
	a.history = append([]session.DisplayEntry{}, a.kept...)
	return dropped, nil
}

func (a *wireAgent) StartTask(_ context.Context, brief string, solo bool) (uint64, string, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	word := "crew"
	if solo {
		word = "solo"
	}
	a.tasks = append(a.tasks, word+":"+brief)
	return uint64(len(a.tasks)), brief, "", nil
}

func (a *wireAgent) Transcript() []session.DisplayEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]session.DisplayEntry{}, a.history...)
}

func (a *wireAgent) WatchQuestions() (<-chan session.Event, func()) {
	return a.questions, func() {}
}

func (a *wireAgent) ResolveQuestion(answer session.Answer) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.answers = append(a.answers, answer)
	return nil
}

// openOver dials a real client against a real engine holding agent, and
// wraps it.
func openOver(t *testing.T, agent *wireAgent) (*remoteEngine, *Hub) {
	t.Helper()
	return openOverAgent(t, agent)
}

// openOverAgent is openOver for an agent that adds doors to a wireAgent.
func openOverAgent(t *testing.T, agent remote.WrappedAgent) (*remoteEngine, *Hub) {
	t.Helper()
	loop, err := remote.Loopback(remote.Hello{Workspace: "/repo", Back: true}, remote.Options{
		Boot: func(remote.Hello) (*remote.Engine, error) {
			return &remote.Engine{Agent: agent, Workspace: "/repo"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	eng, err := OpenRemote(loop.Client)
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewHub(context.Background(), "/repo", eng)
	if err != nil {
		t.Fatal(err)
	}
	go h.Pump()
	t.Cleanup(func() {
		_ = h.Close()
		<-h.Done()
		_ = loop.Close()
	})
	return eng.(*remoteEngine), h
}

// until reads a feed until want arrives, and returns what came before it.
func until(t *testing.T, feed <-chan Event, want string) []Event {
	t.Helper()
	var seen []Event
	timeout := time.After(3 * time.Second)
	for {
		select {
		case ev, ok := <-feed:
			if !ok {
				t.Fatalf("feed closed before %s; saw %+v", want, seen)
			}
			seen = append(seen, ev)
			if ev.Kind == want {
				return seen
			}
		case <-timeout:
			t.Fatalf("no %s; saw %+v", want, seen)
		}
	}
}

func kinds(evs []Event) []string {
	out := make([]string, len(evs))
	for i, ev := range evs {
		out[i] = ev.Kind
	}
	return out
}

func TestAdapterSnapshotIsTheTranscript(t *testing.T) {
	agent := newWireAgent()
	agent.history = []session.DisplayEntry{
		{Role: "user", Text: "hello"},
		{Role: "assistant", Text: "hi there"},
		{Role: "aside", Text: "wake the model", ForModel: true},
		{Role: "tool", Tool: "bash", Hint: "ls", CallID: "c1"},
	}
	_, h := openOver(t, agent)
	att, err := h.Attach(h.Epoch(), 0)
	if err != nil {
		t.Fatal(err)
	}
	snap := att.Snapshot
	if snap == nil || len(snap.History) != 3 || snap.History[2].Tool != "bash" || snap.Running {
		t.Fatalf("snapshot = %+v", snap)
	}
	if snap.Title != "a test conversation" {
		t.Fatalf("title = %q", snap.Title)
	}
}

func TestAdapterStreamsATurnThePhoneStarted(t *testing.T) {
	agent := newWireAgent()
	eng, h := openOver(t, agent)
	att, _ := h.Attach(h.Epoch(), 0)

	if err := eng.Submit(context.Background(), "run the tests", ModeSend, ""); err != nil {
		t.Fatal(err)
	}
	turn := agent.turn(t, 0)
	zero := 0
	turn <- session.Event{Kind: session.EventTextDelta, Text: "Running."}
	turn <- session.Event{Kind: session.EventToolBegin, Tool: "bash", Hint: "go test", CallID: "c1"}
	turn <- session.Event{Kind: session.EventToolEnd, Tool: "bash", Hint: "go test", CallID: "c1", Output: "ok", Exit: &zero}
	turn <- session.Event{Kind: session.EventTurnDone}

	got := kinds(until(t, att.Sub.Events(), KindTurnDone))
	want := []string{KindSaid, KindText, KindToolBegin, KindToolEnd, KindTurnDone}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	agent.mu.Lock()
	sent := agent.sent
	agent.mu.Unlock()
	if len(sent) != 1 || sent[0] != "run the tests" {
		t.Fatalf("engine got %v", sent)
	}

	// A phone attaching now sees the folded turn.
	late, _ := h.Attach(h.Epoch(), 0)
	if n := len(late.Snapshot.History); n != 3 || late.Snapshot.Running {
		t.Fatalf("late snapshot = %+v", late.Snapshot)
	}
}

func TestAdapterQueuesASecondMessageBehindTheRunningTurn(t *testing.T) {
	agent := newWireAgent()
	eng, h := openOver(t, agent)
	att, _ := h.Attach(h.Epoch(), 0)
	if err := eng.Submit(context.Background(), "first", ModeSend, ""); err != nil {
		t.Fatal(err)
	}
	first := agent.turn(t, 0)
	if err := eng.Submit(context.Background(), "second", ModeSend, ""); err != nil {
		t.Fatal(err)
	}
	second := agent.turn(t, 1)
	agent.mu.Lock()
	follows := agent.follows
	agent.mu.Unlock()
	if len(follows) != 1 || follows[0] != "second" {
		t.Fatalf("follow-ups = %v", follows)
	}
	first <- session.Event{Kind: session.EventTurnDone}
	until(t, att.Sub.Events(), KindTurnDone)
	second <- session.Event{Kind: session.EventTextDelta, Text: "next"}
	evs := until(t, att.Sub.Events(), KindText)
	if evs[0].Kind != KindSaid || evs[0].Text != "second" {
		t.Fatalf("the queued message did not open its own turn: %+v", evs)
	}
}

func TestAdapterAnswersAndInterrupts(t *testing.T) {
	agent := newWireAgent()
	eng, h := openOver(t, agent)
	att, _ := h.Attach(h.Epoch(), 0)

	agent.questions <- session.Event{Kind: session.EventQuestion, Question: &session.Question{
		ID: 9, Kind: session.QuestionConsent, Head: "run rm -rf build?", Reason: "cleaning up",
	}}
	evs := until(t, att.Sub.Events(), KindQuestion)
	q := evs[len(evs)-1].Question
	if q.ID != 9 || len(q.Options) == 0 {
		t.Fatalf("question = %+v", q)
	}
	if err := eng.Answer(context.Background(), 9, "consent", "1"); err != nil {
		t.Fatal(err)
	}
	if err := eng.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		agent.mu.Lock()
		done := len(agent.answers) == 1 && agent.stops == 1
		agent.mu.Unlock()
		if done {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	agent.mu.Lock()
	defer agent.mu.Unlock()
	if len(agent.answers) != 1 || agent.answers[0].Key != "1" || agent.answers[0].ID != 9 || agent.stops != 1 {
		t.Fatalf("answers=%+v stops=%d", agent.answers, agent.stops)
	}
}

func TestAdapterClosingEndsTheFeed(t *testing.T) {
	agent := newWireAgent()
	eng, h := openOver(t, agent)
	att, _ := h.Attach(h.Epoch(), 0)
	_ = eng.Close()
	select {
	case <-h.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("hub never saw the engine close")
	}
	for range att.Sub.Events() {
	}
}

// bareEngine is a remoteEngine with no client, for the parts that only
// forward streams.
func bareEngine(t *testing.T) *remoteEngine {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return &remoteEngine{out: make(chan Event, eventRoom), ctx: ctx, cancel: cancel, pumped: map[<-chan session.Event]bool{}}
}

// A turn that reaches the bridge twice, as the running turn does when the
// bridge opens in the middle of it, is drawn once.
func TestAdapterForwardsATurnStreamOnce(t *testing.T) {
	e := bareEngine(t)
	ch := make(chan session.Event, 4)
	e.pumpTurn(turnPlan{turn: 1}, ch)
	e.pumpTurn(turnPlan{turn: 2}, ch)
	ch <- session.Event{Kind: session.EventTextDelta, Text: "a"}
	ch <- session.Event{Kind: session.EventTextDelta, Text: "b"}
	ch <- session.Event{Kind: session.EventTurnDone}
	close(ch)
	got := kinds(until(t, e.out, KindTurnDone))
	if len(got) != 3 {
		t.Fatalf("got %v", got)
	}
	select {
	case ev := <-e.out:
		t.Fatalf("a second copy arrived: %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

// A follow-up the engine turned away at once still shows the message.
func TestAdapterShowsAMessageWhoseTurnClosedEmpty(t *testing.T) {
	e := bareEngine(t)
	ch := make(chan session.Event)
	close(ch)
	e.pumpTurn(turnPlan{turn: 1, said: "and then this", queued: true}, ch)
	got := until(t, e.out, KindSaid)
	if got[0].Text != "and then this" {
		t.Fatalf("got %+v", got)
	}
}

// A steer's tail repeats the running turn, which is forwarded already. Only
// the turn its own words fall through into is new.
func TestAdapterForwardsOnlyTheTurnASteerFallsInto(t *testing.T) {
	e := bareEngine(t)
	e.turn, e.live = 1, 1
	mine := &session.SteerNote{ID: 7, Words: "use the other file"}
	other := &session.SteerNote{ID: 8, Words: "and hurry"}
	tail := make(chan session.Event, 16)
	e.pumpTurn(turnPlan{steered: true}, tail)
	tail <- session.Event{Kind: session.EventSteerAccepted, Steer: mine}
	tail <- session.Event{Kind: session.EventTextDelta, Text: "the running turn"}
	tail <- session.Event{Kind: session.EventSteerAccepted, Steer: other}
	tail <- session.Event{Kind: session.EventTurnDone}
	tail <- session.Event{Kind: session.EventSteerFellThrough, Steer: other}
	tail <- session.Event{Kind: session.EventTextDelta, Text: "not this one's"}
	tail <- session.Event{Kind: session.EventSteerFellThrough, Steer: mine}
	if !waitFor(e.isRunning) {
		t.Fatal("not busy while the fallen-through words wait")
	}
	tail <- session.Event{Kind: session.EventTextDelta, Text: "the steer's own answer"}
	tail <- session.Event{Kind: session.EventTurnDone}
	got := until(t, e.out, KindTurnDone)
	if len(got) != 2 || got[0].Text != "the steer's own answer" || got[0].Turn != 2 {
		t.Fatalf("got %+v", got)
	}
}

// A steer the model took leaves nothing new on its tail.
func TestAdapterForwardsNothingFromAConsumedSteer(t *testing.T) {
	e := bareEngine(t)
	e.turn, e.live = 1, 1
	mine := &session.SteerNote{ID: 3}
	tail := make(chan session.Event, 8)
	e.pumpTurn(turnPlan{steered: true}, tail)
	tail <- session.Event{Kind: session.EventSteerAccepted, Steer: mine}
	tail <- session.Event{Kind: session.EventSteerConsumed, Steer: mine}
	tail <- session.Event{Kind: session.EventTextDelta, Text: "the running turn"}
	tail <- session.Event{Kind: session.EventSteerFellThrough, Steer: mine}
	tail <- session.Event{Kind: session.EventTextDelta, Text: "still the running turn"}
	close(tail)
	select {
	case ev := <-e.out:
		t.Fatalf("forwarded %+v", ev)
	case <-time.After(150 * time.Millisecond):
	}
	if e.isRunning() {
		t.Fatal("a consumed steer left the conversation busy")
	}
}

// waitFor polls cond briefly.
func waitFor(cond func() bool) bool {
	for range 100 {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// A follow-up queued behind a turn keeps the conversation busy after the
// turn before it ends, so the next send queues too rather than being drawn
// as a turn of its own.
func TestAdapterStaysBusyThroughAQueuedFollowUp(t *testing.T) {
	e := bareEngine(t)
	first := make(chan session.Event, 4)
	turn := e.nextTurn()
	e.started(turn, false)
	e.pumpTurn(turnPlan{turn: turn}, first)
	second := make(chan session.Event, 4)
	e.pumpTurn(turnPlan{turn: e.nextTurn(), said: "second", queued: true}, second)

	first <- session.Event{Kind: session.EventTurnDone}
	until(t, e.out, KindTurnDone)
	if !e.isRunning() {
		t.Fatal("idle while a follow-up waits")
	}
	second <- session.Event{Kind: session.EventTextDelta, Text: "on it"}
	until(t, e.out, KindText)
	if !e.isRunning() {
		t.Fatal("idle while the follow-up runs")
	}
	second <- session.Event{Kind: session.EventTurnDone}
	until(t, e.out, KindTurnDone)
	if e.isRunning() {
		t.Fatal("busy after the last turn ended")
	}
}
