package pwabridge

import (
	"context"
	"errors"
	"testing"
	"time"
)

func startHub(t *testing.T, state ...Snapshot) (*Hub, *fakeEngine) {
	t.Helper()
	eng := newFakeEngine()
	if len(state) > 0 {
		eng.state = state[0]
	}
	h, err := NewHub(context.Background(), "/repo", eng)
	if err != nil {
		t.Fatal(err)
	}
	go h.Pump()
	t.Cleanup(func() {
		_ = h.Close()
		<-h.Done()
	})
	return h, eng
}

func next(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("feed closed")
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("no event")
	}
	return Event{}
}

func TestFirstAttachGetsSnapshotThenNumberedEvents(t *testing.T) {
	h, eng := startHub(t, Snapshot{Title: "hello", History: []Entry{{Role: "user", Text: "hi"}}})

	att, err := h.Attach(h.Epoch(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if att.Snapshot == nil || att.Snapshot.Title != "hello" || att.Snapshot.Seq != 0 {
		t.Fatalf("snapshot = %+v", att.Snapshot)
	}
	eng.emit(Event{Kind: KindText, Text: "a"})
	eng.emit(Event{Kind: KindText, Text: "b"})
	if ev := next(t, att.Sub.Events()); ev.Seq != 1 || ev.Text != "a" {
		t.Fatalf("first = %+v", ev)
	}
	if ev := next(t, att.Sub.Events()); ev.Seq != 2 || ev.Text != "b" {
		t.Fatalf("second = %+v", ev)
	}
}

func TestReattachReplaysOnlyWhatWasMissed(t *testing.T) {
	h, eng := startHub(t)
	first, _ := h.Attach(h.Epoch(), 0)
	for _, s := range []string{"a", "b", "c"} {
		eng.emit(Event{Kind: KindText, Text: s})
	}
	next(t, first.Sub.Events())
	next(t, first.Sub.Events())
	next(t, first.Sub.Events())
	first.Sub.Close()

	again, err := h.Attach(h.Epoch(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if again.Snapshot != nil {
		t.Fatal("got a snapshot for a seq the ring covers")
	}
	if len(again.Replay) != 2 || again.Replay[0].Seq != 2 || again.Replay[1].Text != "c" {
		t.Fatalf("replay = %+v", again.Replay)
	}

	current, _ := h.Attach(h.Epoch(), 3)
	if current.Snapshot != nil || len(current.Replay) != 0 {
		t.Fatalf("an up-to-date phone got %+v", current)
	}
}

func TestSeqTheRingForgotOrNeverSawGetsSnapshot(t *testing.T) {
	h, eng := startHub(t)
	sub, _ := h.Attach(h.Epoch(), 0)
	for range RingSize + 10 {
		eng.emit(Event{Kind: KindText, Text: "x"})
	}
	for range RingSize + 10 {
		next(t, sub.Sub.Events())
	}
	old, _ := h.Attach(h.Epoch(), 5)
	if old.Snapshot == nil || old.Snapshot.Seq != RingSize+10 {
		t.Fatalf("evicted seq: %+v", old)
	}
	future, _ := h.Attach(h.Epoch(), 99999)
	if future.Snapshot == nil {
		t.Fatal("a seq from another life of the hub replayed")
	}
	edge, _ := h.Attach(h.Epoch(), 10)
	if edge.Snapshot != nil || len(edge.Replay) != RingSize {
		t.Fatalf("oldest covered seq: snapshot=%v replay=%d", edge.Snapshot != nil, len(edge.Replay))
	}
	if old.Snapshot.Epoch != h.Epoch() {
		t.Fatalf("snapshot epoch %q, hub epoch %q", old.Snapshot.Epoch, h.Epoch())
	}
}

// A hub that was reaped and opened again numbers from 1. A phone still
// holding a seq from the old one must not have the new one's events folded
// onto its old state.
func TestSeqFromAnotherEpochGetsSnapshot(t *testing.T) {
	h, eng := startHub(t)
	sub, _ := h.Attach(h.Epoch(), 0)
	for range 5 {
		eng.emit(Event{Kind: KindText, Text: "x"})
	}
	for range 5 {
		next(t, sub.Sub.Events())
	}
	other, _ := h.Attach("an-older-epoch", 2)
	if other.Snapshot == nil {
		t.Fatal("a seq from another epoch was replayed")
	}
	none, _ := h.Attach("", 2)
	if none.Snapshot == nil {
		t.Fatal("a seq with no epoch was replayed")
	}
}

func TestEveryConnectionSeesEveryEvent(t *testing.T) {
	h, eng := startHub(t)
	a, _ := h.Attach(h.Epoch(), 0)
	b, _ := h.Attach(h.Epoch(), 0)
	if h.Watchers() != 2 {
		t.Fatalf("watchers = %d", h.Watchers())
	}
	eng.emit(Event{Kind: KindTurnDone})
	if next(t, a.Sub.Events()).Kind != KindTurnDone || next(t, b.Sub.Events()).Kind != KindTurnDone {
		t.Fatal("fan-out")
	}
}

func TestSlowConnectionIsDroppedNotWaitedOn(t *testing.T) {
	h, eng := startHub(t)
	slow, _ := h.Attach(h.Epoch(), 0)
	fast, _ := h.Attach(h.Epoch(), 0)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range subscriberRoom + 5 {
			next(t, fast.Sub.Events())
		}
	}()
	for range subscriberRoom + 5 {
		eng.emit(Event{Kind: KindText})
	}
	<-done
	count := 0
	for range slow.Sub.Events() {
		count++
	}
	if count != subscriberRoom {
		t.Fatalf("slow got %d before being dropped", count)
	}
	if h.Watchers() != 1 {
		t.Fatalf("watchers = %d", h.Watchers())
	}
}

func TestEngineStoppingClosesFeedsAndRefusesAttach(t *testing.T) {
	eng := newFakeEngine()
	h, _ := NewHub(context.Background(), "/repo", eng)
	go h.Pump()
	a, _ := h.Attach(h.Epoch(), 0)
	_ = eng.Close()
	<-h.Done()
	if _, ok := <-a.Sub.Events(); ok {
		t.Fatal("feed still open")
	}
	if _, err := h.Attach(h.Epoch(), 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("attach after stop: %v", err)
	}
}
