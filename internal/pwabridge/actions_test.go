package pwabridge

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestAResetStartsANewEpochAndSendsEveryoneBack(t *testing.T) {
	set := &Settings{Model: "m", EffortSupported: true, Effort: "high"}
	h, eng := startHub(t, Snapshot{Title: "t", Settings: set, History: []Entry{{Role: "user", Text: "one"}, {Role: "user", Text: "two"}}})
	old := h.Epoch()
	a, _ := h.Attach(old, 0)
	b, _ := h.Attach(old, 0)
	eng.emit(Event{Kind: KindNotice, Text: "before"})
	eng.emit(Event{Kind: kindReset, history: []Entry{{Role: "user", Text: "one"}}})
	eng.emit(Event{Kind: KindNotice, Text: "after"})

	for _, sub := range []*Subscription{a.Sub, b.Sub} {
		var got []Event
		for ev := range sub.Events() {
			got = append(got, ev)
		}
		// Everything before the reset arrives; nothing after it does.
		if len(got) != 1 || got[0].Text != "before" {
			t.Fatalf("feed before its end: %+v", got)
		}
	}
	if isDone(h) || h.Epoch() == old {
		t.Fatalf("done=%v epoch kept=%v", isDone(h), h.Epoch() == old)
	}

	// Coming back with the old epoch and a seq it numbered is a snapshot.
	again, err := h.Attach(old, 1)
	if err != nil {
		t.Fatal(err)
	}
	snap := again.Snapshot
	if snap == nil || snap.Epoch != h.Epoch() || len(snap.History) != 2 || snap.History[1].Text != "after" {
		t.Fatalf("snapshot after the reset = %+v", snap)
	}
	if snap.Seq != 1 || snap.Title != "t" || snap.Settings == nil || snap.Settings.Model != "m" {
		t.Fatalf("seq=%d title=%q settings=%+v", snap.Seq, snap.Title, snap.Settings)
	}
}

// attached is a phone on a bench, attached, with its engine.
func attached(t *testing.T) (*phone, *fakeEngine, Frame) {
	t.Helper()
	b := newBench(t)
	p := b.dial(t, nil)
	p.next()
	p.send(Action{Type: ActionAttach, Ref: "a", Repo: b.repo})
	snap := p.until(FrameSnapshot)
	return p, <-b.engines, snap
}

func TestSnapshotCarriesTheEnginesSettings(t *testing.T) {
	b := newBench(t)
	b.reg.cfg.Open = func(context.Context, string) (Engine, error) {
		eng := newFakeEngine()
		eng.state = Snapshot{Settings: &Settings{Model: "m1", Effort: "auto", EffortSupported: true}}
		return eng, nil
	}
	p := b.dial(t, nil)
	p.next()
	p.send(Action{Type: ActionAttach, Repo: b.repo})
	snap := p.until(FrameSnapshot)
	if set := snap.Snapshot.Settings; set == nil || set.Model != "m1" || set.Effort != "auto" || !set.EffortSupported {
		t.Fatalf("snapshot settings = %+v", set)
	}
}

func TestEffortAndModelActions(t *testing.T) {
	p, eng, _ := attached(t)
	eng.mu.Lock()
	eng.settings = Settings{Model: "m1", Effort: "auto", EffortSupported: true}
	eng.mu.Unlock()

	cases := []struct {
		name string
		act  Action
		code string // empty for an ack
	}{
		{"a rung", Action{Type: ActionEffort, Effort: "high"}, ""},
		{"a word off the ladder", Action{Type: ActionEffort, Effort: "turbo"}, CodeBadRequest},
		{"no rung", Action{Type: ActionEffort, Effort: "  "}, CodeBadRequest},
		{"a model, trimmed", Action{Type: ActionModel, Model: "  m2 "}, ""},
		{"no model", Action{Type: ActionModel}, CodeBadRequest},
	}
	for i, c := range cases {
		c.act.Ref = "r" + string(rune('a'+i))
		p.send(c.act)
		want := FrameAck
		if c.code != "" {
			want = FrameError
		}
		f := p.until(want)
		if f.Ref != c.act.Ref || f.Code != c.code {
			t.Fatalf("%s: answered %+v", c.name, f)
		}
	}
	eng.mu.Lock()
	got := eng.settings
	eng.mu.Unlock()
	if got.Effort != "high" || got.Model != "m2" {
		t.Fatalf("engine settings = %+v", got)
	}

	// The engine's settings events reach the phone.
	p.send(Action{Type: ActionModel, Ref: "m3", Model: "m3"})
	for {
		f := p.until(FrameEvent)
		if f.Event.Kind == KindSettings && f.Event.Settings.Model == "m3" {
			break
		}
	}

	eng.mu.Lock()
	eng.settings.EffortSupported = false
	eng.mu.Unlock()
	p.send(Action{Type: ActionEffort, Ref: "u", Effort: "low"})
	if f := p.until(FrameError); f.Code != CodeUnsupported || f.Ref != "u" {
		t.Fatalf("effort without a dial answered %+v", f)
	}
}

func TestRewindListAnswersWithPoints(t *testing.T) {
	p, eng, _ := attached(t)
	p.send(Action{Type: ActionRewindList, Ref: "l0"})
	f := p.until(FrameRewindPoints)
	if f.Ref != "l0" || f.Points == nil || len(f.Points) != 0 {
		t.Fatalf("an empty list answered %+v", f)
	}

	eng.mu.Lock()
	eng.points = []RewindPoint{{Index: 1, Label: "fix it", Said: "fix it"}, {Index: 5, Label: "again"}}
	eng.mu.Unlock()
	p.send(Action{Type: ActionRewindList, Ref: "l1"})
	f = p.until(FrameRewindPoints)
	if f.Ref != "l1" || len(f.Points) != 2 || f.Points[1].Index != 5 || f.Points[0].Said != "fix it" {
		t.Fatalf("list answered %+v", f)
	}
}

func TestAnEmptyRewindListIsAnEmptyArrayOnTheWire(t *testing.T) {
	raw, _ := json.Marshal(Frame{Type: FrameRewindPoints, Points: []RewindPoint{}})
	if !strings.Contains(string(raw), `"points":[]`) {
		t.Fatalf("encoded as %s", raw)
	}
	raw, _ = json.Marshal(Frame{Type: FrameAck})
	if strings.Contains(string(raw), "points") {
		t.Fatalf("an ack carries points: %s", raw)
	}
}

func TestRewindToSendsThePhoneBackForAFreshSnapshot(t *testing.T) {
	p, eng, snap := attached(t)
	eng.emit(Event{Kind: KindSaid, Text: "one"})
	eng.emit(Event{Kind: KindTurnDone})
	p.until(FrameEvent)
	p.until(FrameEvent)

	p.send(Action{Type: ActionRewindTo, Ref: "z", Index: 0})
	if f := p.until(FrameError); f.Code != CodeBadRequest || f.Ref != "z" {
		t.Fatalf("index 0 answered %+v", f)
	}

	eng.mu.Lock()
	eng.running = true
	eng.mu.Unlock()
	p.send(Action{Type: ActionRewindTo, Ref: "busy", Index: 1})
	if f := p.until(FrameError); f.Code != CodeBusy || f.Ref != "busy" {
		t.Fatalf("rewind mid-turn answered %+v", f)
	}

	eng.mu.Lock()
	eng.running = false
	eng.after = []Entry{}
	eng.mu.Unlock()
	p.send(Action{Type: ActionRewindTo, Ref: "go", Index: 1})
	var ack, resync bool
	for !ack || !resync {
		f := p.next()
		switch {
		case f.Type == FrameAck && f.Ref == "go":
			ack = true
		case f.Type == FrameError && f.Code == CodeResync:
			resync = true
		case f.Type == FrameError:
			t.Fatalf("rewind answered %+v", f)
		}
	}

	// The app reattaches as it does on any resync.
	p.send(Action{Type: ActionAttach, Ref: "back", Repo: snap.Repo, Epoch: snap.Snapshot.Epoch, LastSeq: 2})
	f := p.until(FrameSnapshot)
	if f.Ref != "back" || f.Snapshot.Epoch == snap.Snapshot.Epoch || len(f.Snapshot.History) != 0 || f.Snapshot.Seq != 0 {
		t.Fatalf("reattach after the rewind: %+v", f.Snapshot)
	}
	eng.mu.Lock()
	defer eng.mu.Unlock()
	if len(eng.rewound) != 1 || eng.rewound[0] != 1 {
		t.Fatalf("rewound = %v", eng.rewound)
	}
}

func TestTaskStartAction(t *testing.T) {
	p, eng, _ := attached(t)
	p.send(Action{Type: ActionTaskStart, Ref: "t0", Brief: " \n "})
	if f := p.until(FrameError); f.Code != CodeBadRequest || f.Ref != "t0" {
		t.Fatalf("an empty brief answered %+v", f)
	}
	p.send(Action{Type: ActionTaskStart, Ref: "t1", Brief: "  write the notes "})
	if f := p.until(FrameAck); f.Ref != "t1" {
		t.Fatalf("task answered %+v", f)
	}
	eng.mu.Lock()
	defer eng.mu.Unlock()
	if len(eng.tasks) != 1 || eng.tasks[0] != "write the notes" {
		t.Fatalf("tasks = %v", eng.tasks)
	}
}

func TestSubmitHandsItsRefToTheEngine(t *testing.T) {
	p, eng, _ := attached(t)
	p.send(Action{Type: ActionSubmit, Ref: "out-7", Text: "hello"})
	p.until(FrameAck)
	eng.mu.Lock()
	refs := eng.refs
	eng.mu.Unlock()
	if len(refs) != 1 || refs[0] != "out-7" {
		t.Fatalf("refs = %v", refs)
	}
	eng.emit(Event{Kind: KindSaid, Text: "hello", Ref: "out-7"})
	if f := p.until(FrameEvent); f.Event.Ref != "out-7" {
		t.Fatalf("said = %+v", f.Event)
	}
}

// What the phone changed before it went still reaches the engine.
func TestChangesSentBeforeThePhoneWentStillLand(t *testing.T) {
	p, eng, _ := attached(t)
	eng.mu.Lock()
	block := make(chan struct{})
	eng.block = block
	eng.mu.Unlock()
	p.send(Action{Type: ActionSubmit, Text: "held"})
	p.send(Action{Type: ActionTaskStart, Brief: "a task"})
	p.send(Action{Type: ActionModel, Model: "m9"})
	_ = p.ws.CloseNow()
	time.Sleep(50 * time.Millisecond)
	close(block)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		eng.mu.Lock()
		done := len(eng.tasks) == 1 && eng.settings.Model == "m9"
		eng.mu.Unlock()
		if done {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("a change sent before the phone went was dropped")
}
