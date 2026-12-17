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

func (f *fakeEngine) Submit(_ context.Context, text, mode string) error {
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

func (f *fakeEngine) emit(ev Event) { f.events <- ev }
