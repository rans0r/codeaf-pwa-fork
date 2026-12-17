package pwabridge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
)

// Engine is one open conversation, as the hub needs it. adapter.go is the
// real one; the tests use a fake. Events are sent without a Seq: the hub
// numbers them.
type Engine interface {
	// State is the conversation as it stood when the engine was opened. The
	// hub asks once and keeps it current by folding Events into it.
	State(ctx context.Context) (Snapshot, error)
	// Events is everything that happens after State. It is closed when the
	// engine goes away.
	Events() <-chan Event
	// Submit sends a message. ref is the action's, for the said event the
	// message produces.
	Submit(ctx context.Context, text, mode, ref string) error
	Answer(ctx context.Context, questionID uint64, kind, key string) error
	Interrupt(ctx context.Context) error
	Take(ctx context.Context) error
	// SetEffort and SetModel change the conversation's settings. A change
	// that moved them is followed by a KindSettings event.
	SetEffort(ctx context.Context, rung string) error
	SetModel(ctx context.Context, model string) error
	// RewindPoints is where the conversation can be cut, oldest first.
	RewindPoints(ctx context.Context) ([]RewindPoint, error)
	// Rewind cuts the conversation at a point's Index and then sends a
	// kindReset event with the history as it now stands.
	Rewind(ctx context.Context, index int) error
	// StartTask hands a brief to a background task, as `/task` does.
	StartTask(ctx context.Context, brief string) error
	Close() error
}

// refusal is an engine's no that names its own error code, so the phone can
// tell a bad request or a busy conversation from a failure.
type refusal struct{ code, msg string }

func (r *refusal) Error() string { return r.msg }

func refuse(code, msg string) error { return &refusal{code: code, msg: msg} }

// RingSize is how many events a hub keeps for a phone that comes back from a
// locked screen. Past it, the phone gets a fresh snapshot instead.
const RingSize = 500

// subscriberRoom is how far one connection may fall behind before the hub
// drops it. The app reattaches with its last seq and loses nothing that is
// still in the ring.
const subscriberRoom = 1024

// ErrClosed is what a hub answers once its engine has gone.
var ErrClosed = errors.New("this conversation's engine has stopped")

// Hub fans one engine's events out to every connection attached to its repo,
// numbering them and keeping the last RingSize for replay.
type Hub struct {
	repo   string
	engine Engine

	mu sync.Mutex
	// epoch names this life of the hub's history. Seqs restart at 1 in every
	// epoch, so a seq is only worth replaying from inside the epoch that
	// numbered it. A rewind starts a new one.
	epoch  string
	state  *state
	seq    uint64
	ring   []Event // oldest first, at most RingSize
	subs   map[*Subscription]struct{}
	closed bool
	done   chan struct{}
}

// Subscription is one connection's view of a hub.
type Subscription struct {
	hub *Hub
	ch  chan Event
	// once guards closing ch, which both Close and the hub can do.
	once sync.Once
}

// Events is this connection's feed. It is closed when the connection fell
// too far behind or the engine stopped; Hub.Done says which.
func (s *Subscription) Events() <-chan Event { return s.ch }

// Close detaches the connection.
func (s *Subscription) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	s.drop()
}

// drop is Close with the hub's lock already held.
func (s *Subscription) drop() {
	if _, ok := s.hub.subs[s]; !ok {
		return
	}
	delete(s.hub.subs, s)
	s.once.Do(func() { close(s.ch) })
}

// NewHub reads the engine's state. The caller runs Pump on a goroutine of
// its own to start the events flowing.
func NewHub(ctx context.Context, repo string, engine Engine) (*Hub, error) {
	snap, err := engine.State(ctx)
	if err != nil {
		return nil, err
	}
	return &Hub{
		repo:   repo,
		engine: engine,
		epoch:  newEpoch(),
		state:  newState(snap),
		subs:   map[*Subscription]struct{}{},
		done:   make(chan struct{}),
	}, nil
}

func newEpoch() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Epoch names this life of the hub's history; see [Hub.epoch].
func (h *Hub) Epoch() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.epoch
}

// Repo is the workspace this hub serves.
func (h *Hub) Repo() string { return h.repo }

// Engine is the conversation behind this hub, for actions.
func (h *Hub) Engine() Engine { return h.engine }

// Done is closed once the engine's events have ended.
func (h *Hub) Done() <-chan struct{} { return h.done }

// Pump reads the engine until its events end. It returns when they do.
func (h *Hub) Pump() {
	for ev := range h.engine.Events() {
		h.publish(ev)
	}
	h.mu.Lock()
	h.closed = true
	// done is closed before the feeds, so a connection whose feed ends can
	// tell a stopped engine from being dropped for falling behind.
	close(h.done)
	for s := range h.subs {
		s.drop()
	}
	h.mu.Unlock()
}

// publish numbers one event, keeps it, and hands it to every subscriber.
func (h *Hub) publish(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ev.Kind == kindReset {
		h.reset(ev.history)
		return
	}
	h.seq++
	ev.Seq = h.seq
	h.state.fold(ev)
	if len(h.ring) == RingSize {
		copy(h.ring, h.ring[1:])
		h.ring = h.ring[:RingSize-1]
	}
	h.ring = append(h.ring, ev)
	for s := range h.subs {
		select {
		case s.ch <- ev:
		default:
			// A connection this far behind is better reattached than
			// blocked on: it comes back with its last seq.
			s.drop()
		}
	}
}

// reset starts a new epoch over a history the engine rewrote. No event can
// say "the past changed", so nothing is replayed across it: every connection
// is dropped, is told to resync, and comes back with the old epoch to a fresh
// snapshot. It arrives on the engine's feed, so it lands after every event
// sent before the rewind and before any sent after it.
func (h *Hub) reset(history []Entry) {
	snap := h.state.snap
	snap.History = history
	snap.Truncated = false
	h.state = newState(snap)
	h.epoch = newEpoch()
	h.seq = 0
	h.ring = nil
	for s := range h.subs {
		s.drop()
	}
}

// Attachment is what a connection gets when it attaches: either the events it
// missed (Replay, possibly empty) or a whole Snapshot, never both, followed
// by everything on Sub.
type Attachment struct {
	Replay   []Event
	Snapshot *Snapshot
	Sub      *Subscription
}

// Attach subscribes a connection. A lastSeq from this epoch that the ring
// still covers gets the events after it; anything else (zero, a seq from
// before the ring, or one from another epoch) gets a snapshot.
func (h *Hub) Attach(epoch string, lastSeq uint64) (Attachment, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return Attachment{}, ErrClosed
	}
	sub := &Subscription{hub: h, ch: make(chan Event, subscriberRoom)}
	if replay, ok := h.since(lastSeq); ok && epoch == h.epoch {
		h.subs[sub] = struct{}{}
		return Attachment{Replay: replay, Sub: sub}, nil
	}
	// The snapshot is copied under the lock that numbers events, so it is
	// exactly the conversation at h.seq.
	snap := h.state.copy(h.seq)
	snap.Epoch = h.epoch
	h.subs[sub] = struct{}{}
	return Attachment{Snapshot: &snap, Sub: sub}, nil
}

// since is the events after lastSeq, and whether the ring covers them.
func (h *Hub) since(lastSeq uint64) ([]Event, bool) {
	if lastSeq == 0 || lastSeq > h.seq {
		return nil, false
	}
	if lastSeq == h.seq {
		return []Event{}, true
	}
	if len(h.ring) == 0 || lastSeq+1 < h.ring[0].Seq {
		return nil, false
	}
	// The offset is less than RingSize, which the checks above guarantee.
	start := int(lastSeq + 1 - h.ring[0].Seq) //nolint:gosec // bounded by RingSize
	out := make([]Event, len(h.ring)-start)
	copy(out, h.ring[start:])
	return out, true
}

// Title is the conversation's name as the hub last folded it.
func (h *Hub) Title() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state.snap.Title
}

// Watchers is how many connections are attached right now.
func (h *Hub) Watchers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Close stops the engine. Pump returns once its events end.
func (h *Hub) Close() error { return h.engine.Close() }
