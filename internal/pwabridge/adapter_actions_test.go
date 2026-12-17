package pwabridge

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Agent-Field/codeaf/internal/session"
)

// effortAgent is a wireAgent whose engine has the thinking dial, so the
// welcome says effort is supported.
type effortAgent struct {
	*wireAgent
	rung string
}

func (a *effortAgent) ConversationEffort() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.rung
}

func (a *effortAgent) ResolvedEffort() string { return a.ConversationEffort() }

func (a *effortAgent) SetConversationEffort(rung string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rung = rung
	return true
}

func codeOf(err error) string {
	var r *refusal
	if errors.As(err, &r) {
		return r.code
	}
	return ""
}

func TestAdapterSnapshotCarriesTheSettings(t *testing.T) {
	_, h := openOver(t, newWireAgent())
	att, _ := h.Attach(h.Epoch(), 0)
	set := att.Snapshot.Settings
	if set == nil || set.Model != "test-model" || set.EffortSupported || set.Effort != "" {
		t.Fatalf("settings = %+v", set)
	}
}

func TestAdapterRefusesEffortWithoutADial(t *testing.T) {
	eng, _ := openOver(t, newWireAgent())
	if err := eng.SetEffort(context.Background(), "high"); codeOf(err) != CodeUnsupported {
		t.Fatalf("effort on an engine with no dial: %v", err)
	}
}

func TestAdapterSetsEffortAndSaysSo(t *testing.T) {
	agent := &effortAgent{wireAgent: newWireAgent()}
	eng, h := openOverAgent(t, agent)
	att, _ := h.Attach(h.Epoch(), 0)
	if set := att.Snapshot.Settings; set == nil || !set.EffortSupported || set.Effort != "auto" {
		t.Fatalf("a dial nobody has set reads %+v", set)
	}

	if err := eng.SetEffort(context.Background(), "turbo"); codeOf(err) != CodeBadRequest || !strings.Contains(err.Error(), "xhigh") {
		t.Fatalf("a word not on the ladder: %v", err)
	}
	if err := eng.SetEffort(context.Background(), "High"); err != nil {
		t.Fatal(err)
	}
	evs := until(t, att.Sub.Events(), KindSettings)
	if set := evs[len(evs)-1].Settings; set.Effort != "high" || !set.EffortSupported || set.Model != "test-model" {
		t.Fatalf("settings event = %+v", set)
	}
	if got := agent.ConversationEffort(); got != "high" {
		t.Fatalf("engine rung = %q", got)
	}

	// auto clears the dial, which the engine hears as no rung at all.
	if err := eng.SetEffort(context.Background(), "auto"); err != nil {
		t.Fatal(err)
	}
	evs = until(t, att.Sub.Events(), KindSettings)
	if set := evs[len(evs)-1].Settings; set.Effort != "auto" {
		t.Fatalf("after auto: %+v", set)
	}
	if got := agent.ConversationEffort(); got != "" {
		t.Fatalf("engine rung after auto = %q", got)
	}
}

func TestAdapterSetsTheModelAndSaysSo(t *testing.T) {
	agent := newWireAgent()
	eng, h := openOver(t, agent)
	att, _ := h.Attach(h.Epoch(), 0)
	if err := eng.SetModel(context.Background(), "other-model"); err != nil {
		t.Fatal(err)
	}
	evs := until(t, att.Sub.Events(), KindSettings)
	if set := evs[len(evs)-1].Settings; set.Model != "other-model" {
		t.Fatalf("settings event = %+v", set)
	}
	if got := agent.Model(); got != "other-model" {
		t.Fatalf("engine model = %q", got)
	}
	// The hub folded it, so a phone arriving now sees it too.
	late, _ := h.Attach(h.Epoch(), 0)
	if set := late.Snapshot.Settings; set == nil || set.Model != "other-model" {
		t.Fatalf("late snapshot settings = %+v", set)
	}
}

func TestAdapterListsTheMessagesToRewindTo(t *testing.T) {
	agent := newWireAgent()
	long := strings.Repeat("x", rewindSaidRoom+1)
	agent.points = []session.RewindPoint{
		{Index: 1, Turn: true, Said: "\n  fix the parser\nand its tests"},
		{Index: 2},
		{Index: 3, Turn: true, Said: long},
	}
	eng, _ := openOver(t, agent)
	points, err := eng.RewindPoints(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 2 {
		t.Fatalf("points = %+v", points)
	}
	if p := points[0]; p.Index != 1 || p.Label != "fix the parser" || p.Said != "\n  fix the parser\nand its tests" {
		t.Fatalf("first point = %+v", p)
	}
	if p := points[1]; p.Index != 3 || p.Said != "" || len([]rune(p.Label)) != rewindLabelRoom || !strings.HasSuffix(p.Label, "…") {
		t.Fatalf("a long message's point = %+v", p)
	}
}

func TestRewindListKeepsTheNewest(t *testing.T) {
	var points []session.RewindPoint
	for i := 1; i <= rewindRoom+5; i++ {
		points = append(points, session.RewindPoint{Index: i, Turn: true, Said: "m"})
	}
	got := rewindPointsOf(points)
	if len(got) != rewindRoom || got[0].Index != 6 || got[len(got)-1].Index != rewindRoom+5 {
		t.Fatalf("kept %d points from %d to %d", len(got), got[0].Index, got[len(got)-1].Index)
	}
	if empty := rewindPointsOf(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("no points reads %#v", empty)
	}
}

func TestAdapterRewindStartsANewEpoch(t *testing.T) {
	agent := newWireAgent()
	agent.history = []session.DisplayEntry{
		{Role: "user", Text: "one"},
		{Role: "assistant", Text: "first answer"},
		{Role: "user", Text: "two"},
		{Role: "assistant", Text: "second answer"},
	}
	agent.kept = agent.history[:2]
	eng, h := openOver(t, agent)
	old := h.Epoch()
	att, _ := h.Attach(old, 0)

	if err := eng.Rewind(context.Background(), 3); err != nil {
		t.Fatal(err)
	}
	for range att.Sub.Events() {
		// The feed ends: the phone is told to resync.
	}
	if isDone(h) {
		t.Fatal("a rewind stopped the hub")
	}
	again, err := h.Attach(old, 0)
	if err != nil {
		t.Fatal(err)
	}
	snap := again.Snapshot
	if snap == nil || snap.Epoch == old || len(snap.History) != 2 || snap.History[1].Text != "first answer" {
		t.Fatalf("after the rewind: %+v", snap)
	}
	agent.mu.Lock()
	cuts := agent.cuts
	agent.mu.Unlock()
	if len(cuts) != 1 || cuts[0] != 3 {
		t.Fatalf("cuts = %v", cuts)
	}
}

func TestAdapterRefusesARewindWhileATurnRuns(t *testing.T) {
	agent := newWireAgent()
	eng, _ := openOver(t, agent)
	if err := eng.Submit(context.Background(), "go", ModeSend, ""); err != nil {
		t.Fatal(err)
	}
	if err := eng.Rewind(context.Background(), 1); codeOf(err) != CodeBusy {
		t.Fatalf("rewind mid-turn: %v", err)
	}
	agent.mu.Lock()
	defer agent.mu.Unlock()
	if len(agent.cuts) != 0 {
		t.Fatalf("the engine was asked to cut: %v", agent.cuts)
	}
}

func TestAdapterStartsATaskAsSlashTaskDoes(t *testing.T) {
	t.Setenv("CODEAF_PROFILE_DIR", t.TempDir())
	agent := newWireAgent()
	eng, _ := openOver(t, agent)
	if err := eng.StartTask(context.Background(), "write the release notes"); err != nil {
		t.Fatal(err)
	}
	if err := eng.StartTask(context.Background(), "solo fix the parser"); err != nil {
		t.Fatal(err)
	}
	if err := eng.StartTask(context.Background(), "solo"); codeOf(err) != CodeBadRequest {
		t.Fatalf("solo with no brief: %v", err)
	}
	agent.mu.Lock()
	defer agent.mu.Unlock()
	if len(agent.tasks) != 2 || agent.tasks[0] != "crew:write the release notes" || agent.tasks[1] != "solo:fix the parser" {
		t.Fatalf("tasks = %v", agent.tasks)
	}
}

func TestAdapterSaidCarriesTheSubmitsRef(t *testing.T) {
	agent := newWireAgent()
	eng, h := openOver(t, agent)
	att, _ := h.Attach(h.Epoch(), 0)
	if err := eng.Submit(context.Background(), "first", ModeSend, "s1"); err != nil {
		t.Fatal(err)
	}
	if evs := until(t, att.Sub.Events(), KindSaid); evs[len(evs)-1].Ref != "s1" {
		t.Fatalf("said = %+v", evs[len(evs)-1])
	}
	first := agent.turn(t, 0)
	// A message queued behind the turn carries its ref where its turn starts.
	if err := eng.Submit(context.Background(), "second", ModeQueue, "s2"); err != nil {
		t.Fatal(err)
	}
	second := agent.turn(t, 1)
	first <- session.Event{Kind: session.EventTurnDone}
	until(t, att.Sub.Events(), KindTurnDone)
	second <- session.Event{Kind: session.EventTextDelta, Text: "next"}
	evs := until(t, att.Sub.Events(), KindText)
	if said := evs[0]; said.Kind != KindSaid || said.Text != "second" || said.Ref != "s2" {
		t.Fatalf("queued said = %+v", said)
	}
}

func TestAdapterRefusesAutoAsAModelName(t *testing.T) {
	agent := newWireAgent()
	eng, _ := openOver(t, agent)
	before := agent.Model()
	if err := eng.SetModel(context.Background(), " Auto "); codeOf(err) != CodeBadRequest {
		t.Fatalf("set model auto: %v", err)
	}
	if got := agent.Model(); got != before {
		t.Fatalf("engine model = %q, want it left at %q", got, before)
	}
}

func TestAdapterRefusesARewindToAPointThatIsGone(t *testing.T) {
	agent := newWireAgent()
	agent.cutErr = errors.New("session: 999 is not a rewind point; the nearest is 3")
	eng, _ := openOver(t, agent)
	if err := eng.Rewind(context.Background(), 999); codeOf(err) != CodeBadRequest {
		t.Fatalf("rewind to a stale index: %v", err)
	}
}
