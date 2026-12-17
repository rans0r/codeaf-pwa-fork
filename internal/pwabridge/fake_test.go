package pwabridge

import (
	"context"
	"sync"
)

// fakeEngine is an Engine a test drives by hand.
type fakeEngine struct {
	mu        sync.Mutex
	state     Snapshot
	events    chan Event
	submitted []string
	answered  []string
	cancels   int
	takes     int
	closed    bool
	// refs is each submit's ref, in order.
	refs []string
	// running makes Rewind refuse, as a real engine does mid-turn.
	running  bool
	settings Settings
	points   []RewindPoint
	rewound  []int
	tasks    []string
	// after is the history a rewind leaves.
	after []Entry
	// block, when set, holds every Submit until it is closed, and entered
	// hears of each Submit that is being held.
	block   chan struct{}
	entered chan struct{}
}

func newFakeEngine() *fakeEngine {
	return &fakeEngine{events: make(chan Event, 64)}
}

func (f *fakeEngine) State(context.Context) (Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state, nil
}

func (f *fakeEngine) Events() <-chan Event { return f.events }

func (f *fakeEngine) Submit(_ context.Context, text, mode, ref string) error {
	f.mu.Lock()
	block, entered := f.block, f.entered
	f.mu.Unlock()
	if block != nil {
		if entered != nil {
			entered <- struct{}{}
		}
		<-block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.submitted = append(f.submitted, mode+":"+text)
	f.refs = append(f.refs, ref)
	return nil
}

// fakeRungs is enough of the ladder to refuse a word that is not on it.
var fakeRungs = map[string]bool{"auto": true, "low": true, "medium": true, "high": true, "xhigh": true, "max": true}

func (f *fakeEngine) SetEffort(_ context.Context, rung string) error {
	f.mu.Lock()
	if !f.settings.EffortSupported {
		f.mu.Unlock()
		return refuse(CodeUnsupported, "no effort here")
	}
	if !fakeRungs[rung] {
		f.mu.Unlock()
		return refuse(CodeBadRequest, rung+" is not an effort")
	}
	f.settings.Effort = rung
	now := f.settings
	f.mu.Unlock()
	f.emit(Event{Kind: KindSettings, Settings: &now})
	return nil
}

func (f *fakeEngine) SetModel(_ context.Context, model string) error {
	f.mu.Lock()
	f.settings.Model = model
	now := f.settings
	f.mu.Unlock()
	f.emit(Event{Kind: KindSettings, Settings: &now})
	return nil
}

func (f *fakeEngine) RewindPoints(context.Context) ([]RewindPoint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]RewindPoint{}, f.points...), nil
}

func (f *fakeEngine) Rewind(_ context.Context, index int) error {
	f.mu.Lock()
	if f.running {
		f.mu.Unlock()
		return refuse(CodeBusy, "a turn is running")
	}
	f.rewound = append(f.rewound, index)
	after := f.after
	f.mu.Unlock()
	f.emit(Event{Kind: kindReset, history: after})
	return nil
}

func (f *fakeEngine) StartTask(_ context.Context, brief string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tasks = append(f.tasks, brief)
	return nil
}

func (f *fakeEngine) Answer(_ context.Context, id uint64, kind, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answered = append(f.answered, kind+"/"+key)
	_ = id
	return nil
}

func (f *fakeEngine) Interrupt(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels++
	return nil
}

func (f *fakeEngine) Take(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.takes++
	return nil
}

func (f *fakeEngine) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.events)
	}
	return nil
}

// emit sends an event unless the engine has closed, which an action still
// draining after its phone went can race with.
func (f *fakeEngine) emit(ev Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.events <- ev
	}
}
